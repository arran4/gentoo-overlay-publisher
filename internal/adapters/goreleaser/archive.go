package goreleaser

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/release"
	"github.com/ulikunitz/xz"
	"golang.org/x/crypto/blake2b"
)

const maxArchiveSize = 256 << 20
const maxUnpackedSize = 1 << 30

func inspectArchive(input archiveInput, data []byte) (release.Archive, error) {
	if input.asset.Size <= 0 || input.asset.Size > maxArchiveSize || int64(len(data)) != input.asset.Size {
		return release.Archive{}, errors.New("download size differs from published asset size or exceeds the archive limit")
	}
	sha := sha256.Sum256(data)
	hash := hex.EncodeToString(sha[:])
	if input.asset.Digest != "" && !strings.EqualFold(input.asset.Digest, "sha256:"+hash) {
		return release.Archive{}, errors.New("download does not match the verified release SHA256 digest")
	}
	blake := blake2b.Sum512(data)
	sha512digest := sha512.Sum512(data)
	hashes := map[string]string{"SHA256": hash, "SHA512": hex.EncodeToString(sha512digest[:]), "BLAKE2B": hex.EncodeToString(blake[:])}
	if input.asset.Digest == "" && (input.checksum.digest == "" || !strings.EqualFold(input.checksum.digest, hashes[input.checksum.algorithm])) {
		return release.Archive{}, fmt.Errorf("download does not match the verified release %s digest", input.checksum.algorithm)
	}

	members := make(map[string]bool)
	elfMembers := make(map[string]string)
	paths := make(map[string]bool) // true for regular files, false for directories
	wrapped := strings.TrimSuffix(input.wrapped, "/")
	if wrapped != "" && !validMember(wrapped) {
		return release.Archive{}, errors.New("unsafe archive directory wrapper")
	}
	var total int64
	visit := func(name string, directory, regular, executable bool, size int64, contents io.Reader) error {
		name = strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
		if directory && (name == "" || name == ".") {
			return nil
		}
		if !validMember(name) || !directory && !regular {
			return errors.New("archive contains an unsafe path or non-regular member")
		}
		if size < 0 || size > maxUnpackedSize-total || len(paths) >= 20_000 {
			return errors.New("archive exceeds unpacked size or member limit")
		}
		total += size
		if _, exists := paths[name]; exists {
			return errors.New("archive has duplicate member paths")
		}
		paths[name] = regular
		if directory {
			return nil
		}
		if wrapped != "" {
			relative, ok := strings.CutPrefix(name, wrapped+"/")
			if !ok || !validMember(relative) {
				return errors.New("archive member differs from the declared wrapper")
			}
			name = relative
		}
		members[name] = true
		if executable {
			const minimumELFHeader = 52
			var sample [64]byte
			count, err := io.ReadFull(contents, sample[:])
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return errors.New("could not read executable archive member")
			}
			if count >= minimumELFHeader {
				if arch := elfArch(sample[:count]); arch != "" {
					elfMembers[name] = arch
				}
			}
		}
		return nil
	}
	if err := scanArchive(input.format, data, visit); err != nil {
		return release.Archive{}, err
	}
	for name := range paths {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if paths[parent] {
				return release.Archive{}, errors.New("archive places a child below a regular file")
			}
		}
	}
	if input.indexed != nil {
		for _, file := range input.indexed.Extra.Files {
			_, exists := paths[path.Join(wrapped, file)]
			if !exists {
				return release.Archive{}, errors.New("dist artifact files do not match published archive members")
			}
		}
	}

	var binaries []string
	if len(input.bins) == 0 {
		for name, arch := range elfMembers {
			if arch == input.arch {
				binaries = append(binaries, name)
			}
		}
		if len(binaries) != 1 {
			return release.Archive{}, errors.New("archive does not identify exactly one executable for its architecture; supply GoReleaser build hints or verified dist metadata")
		}
	} else {
		strip := input.stripBinaryDirectory != nil && *input.stripBinaryDirectory
		for _, binary := range input.bins {
			wanted := archiveBinaryPath(binary, strip)
			if base := path.Base(wanted); input.stripBinaryDirectory == nil && base != wanted && elfMembers[base] == input.arch {
				if elfMembers[wanted] == input.arch {
					return release.Archive{}, errors.New("GoReleaser binary matches both the original and stripped paths; supply its tagged archive configuration")
				}
				wanted = base
			}
			if elfMembers[wanted] != input.arch {
				return release.Archive{}, errors.New("configured executable is missing or has the wrong Linux architecture")
			}
			binaries = append(binaries, wanted)
		}
	}

	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	slices.Sort(names)
	slices.Sort(binaries)
	return release.Archive{
		ID: input.id, Name: input.asset.Name, URL: input.asset.URL,
		GOOS: "linux", GOARCH: input.arch, Variant: input.arm, WrappedIn: wrapped, Size: int64(len(data)),
		Hashes:  hashes,
		Members: names, Binaries: slices.Compact(binaries),
	}, nil
}

func archiveBinaryPath(name string, strip bool) string {
	name = strings.TrimPrefix(name, "./")
	if strip {
		return path.Base(name)
	}
	return name
}

func normalizedBinaryPaths(names []string, strip bool) []string {
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, archiveBinaryPath(name, strip))
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func validMember(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, "\\\x00\r\n")
}

type archiveVisitor func(string, bool, bool, bool, int64, io.Reader) error

func scanArchive(format string, data []byte, visit archiveVisitor) error {
	if format == "zip" {
		reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return errors.New("could not read ZIP archive")
		}
		for _, entry := range reader.File {
			mode := entry.Mode()
			size := entry.UncompressedSize64
			if entry.FileHeader.UncompressedSize64 > maxUnpackedSize {
				return errors.New("ZIP entry exceeds unpacked limit")
			}
			file, err := entry.Open()
			if err != nil {
				return errors.New("could not read ZIP member")
			}
			err = visit(entry.Name, mode.IsDir(), mode.IsRegular(), mode&0o111 != 0, int64(size), file)
			if err == nil {
				_, err = io.Copy(io.Discard, io.LimitReader(file, int64(size)+1))
			}
			file.Close()
			if err != nil {
				return errors.New("invalid ZIP member")
			}
		}
		return nil
	}
	var plain io.Reader = bytes.NewReader(data)
	switch format {
	case "tar.gz", "tgz":
		compressed, err := gzip.NewReader(plain)
		if err != nil {
			return errors.New("could not read gzip archive")
		}
		defer compressed.Close()
		plain = compressed
	case "tar.xz", "txz":
		compressed, err := (xz.ReaderConfig{DictCap: 64 << 20}).NewReader(plain)
		if err != nil {
			return errors.New("could not read xz archive")
		}
		plain = compressed
	case "tar":
	default:
		return errors.New("unsupported archive format")
	}
	limited := &io.LimitedReader{R: plain, N: maxUnpackedSize + (32 << 20)}
	reader := tar.NewReader(limited)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			if _, err := io.Copy(io.Discard, limited); err != nil || limited.N == 0 {
				return errors.New("archive is truncated or exceeds unpacked limit")
			}
			return nil
		}
		if err != nil {
			return errors.New("could not read tar archive")
		}
		if err := visit(header.Name, header.Typeflag == tar.TypeDir,
			header.Typeflag == tar.TypeReg, header.Mode&0o111 != 0, header.Size, reader); err != nil {
			return err
		}
	}
}

func elfArch(header []byte) string {
	if !bytes.Equal(header[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		return ""
	}
	var order binary.ByteOrder
	switch elf.Data(header[5]) {
	case elf.ELFDATA2LSB:
		order = binary.LittleEndian
	case elf.ELFDATA2MSB:
		order = binary.BigEndian
	default:
		return ""
	}
	switch elf.Type(order.Uint16(header[16:18])) {
	case elf.ET_DYN, elf.ET_EXEC:
	default:
		return ""
	}
	class := elf.Class(header[4])
	machine := elf.Machine(order.Uint16(header[18:20]))
	switch {
	case class == elf.ELFCLASS32 && machine == elf.EM_386 && order == binary.LittleEndian:
		return "386"
	case class == elf.ELFCLASS32 && machine == elf.EM_ARM && order == binary.LittleEndian:
		return "arm"
	case class == elf.ELFCLASS64 && machine == elf.EM_X86_64 && order == binary.LittleEndian:
		return "amd64"
	case class == elf.ELFCLASS64 && machine == elf.EM_AARCH64 && order == binary.LittleEndian:
		return "arm64"
	case class == elf.ELFCLASS64 && machine == elf.EM_LOONGARCH && order == binary.LittleEndian:
		return "loong64"
	case class == elf.ELFCLASS64 && machine == elf.EM_RISCV && order == binary.LittleEndian:
		return "riscv64"
	case class == elf.ELFCLASS64 && machine == elf.EM_S390 && order == binary.BigEndian:
		return "s390x"
	default:
		return ""
	}
}

func corroborateLocal(options ArchiveOptions, item indexedArchive, remote release.Archive) error {
	root := options.DistDirectory
	if root == "" {
		root = "dist"
	}
	name := item.Path
	if options.WorkingDirectory != "" {
		if !filepath.IsAbs(root) {
			root = filepath.Join(options.WorkingDirectory, root)
		}
		if !filepath.IsAbs(name) {
			name = filepath.Join(options.WorkingDirectory, name)
		}
	}
	relative, err := filepath.Rel(root, name)
	relative = filepath.ToSlash(relative)
	if err != nil || !validMember(relative) || path.Base(relative) != item.Name {
		return errors.New("dist archive path does not stay inside the configured artifact directory")
	}
	file, err := options.Dist.Open(relative)
	if err != nil {
		return errors.New("could not open matching dist archive")
	}
	defer file.Close()
	status, err := file.Stat()
	if err != nil || !status.Mode().IsRegular() || status.Size() != remote.Size {
		return errors.New("dist archive size or type differs from the published asset")
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(file, remote.Size+1))
	if err != nil || n != remote.Size || remote.Hashes["SHA256"] != hex.EncodeToString(sum.Sum(nil)) {
		return fmt.Errorf("dist archive bytes do not match the selected published release")
	}
	return nil
}
