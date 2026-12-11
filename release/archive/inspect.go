// Package archive inspects already downloaded binary archives without a release provider.
package archive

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
	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/release"
	"github.com/ulikunitz/xz"
	"golang.org/x/crypto/blake2b"
)

// MaxSize is the maximum compressed archive size accepted by Inspect.
const MaxSize = 256 << 20
const maxUnpackedSize = 1 << 30

// Options describes expected release facts and explicit binary paths. Size and
// a checksum from trusted release metadata are required. Wrapper is relative
// to the archive root; BinaryPaths are relative to the wrapper. A nil
// StripBinaryDirectory allows an unambiguous original or stripped path.
type Options struct {
	ID                   string
	Name                 string
	URL                  string
	Architecture         string
	Variant              string
	Format               string
	Wrapper              string
	Size                 int64
	Digest               string
	ChecksumAlgorithm    string
	Checksum             string
	BinaryPaths          []string
	ExpectedFiles        []string
	StripBinaryDirectory *bool
}

// Inspect reads bounded archive bytes and returns the verified release model.
func Inspect(r io.Reader, input Options) (release.Archive, error) {
	if r == nil || input.Size <= 0 || input.Size > MaxSize {
		return release.Archive{}, errors.New("invalid archive reader or size")
	}
	data, err := io.ReadAll(io.LimitReader(r, input.Size+1))
	if err != nil {
		return release.Archive{}, errors.New("could not read archive")
	}
	return InspectBytes(data, input)
}

// InspectBytes avoids copying archive bytes already held by the caller.
func InspectBytes(data []byte, input Options) (release.Archive, error) {
	if input.Size <= 0 || input.Size > MaxSize || int64(len(data)) != input.Size {
		return release.Archive{}, errors.New("download size differs from published asset size or exceeds the archive limit")
	}
	sha := sha256.Sum256(data)
	hash := hex.EncodeToString(sha[:])
	if input.Digest != "" && !strings.EqualFold(input.Digest, "sha256:"+hash) {
		return release.Archive{}, errors.New("download does not match the verified release SHA256 digest")
	}
	blake := blake2b.Sum512(data)
	sha512digest := sha512.Sum512(data)
	hashes := map[string]string{"SHA256": hash, "SHA512": hex.EncodeToString(sha512digest[:]), "BLAKE2B": hex.EncodeToString(blake[:])}
	if input.Digest == "" && (input.Checksum == "" || !strings.EqualFold(input.Checksum, hashes[input.ChecksumAlgorithm])) {
		return release.Archive{}, fmt.Errorf("download does not match the verified release %s digest", input.ChecksumAlgorithm)
	}

	members := make(map[string]bool)
	elfMembers := make(map[string]string)
	paths := make(map[string]bool) // true for regular files, false for directories
	wrapped := strings.TrimSuffix(input.Wrapper, "/")
	if wrapped != "" && !ValidMember(wrapped) {
		return release.Archive{}, errors.New("unsafe archive directory wrapper")
	}
	var total int64
	visit := func(name string, directory, regular, executable bool, size int64, contents io.Reader) error {
		name = strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
		if directory && (name == "" || name == ".") {
			return nil
		}
		if !ValidMember(name) || !directory && !regular {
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
			if !ok || !ValidMember(relative) {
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
	if err := scanArchive(input.Format, data, visit); err != nil {
		return release.Archive{}, err
	}
	for name := range paths {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if paths[parent] {
				return release.Archive{}, errors.New("archive places a child below a regular file")
			}
		}
	}
	if len(input.ExpectedFiles) > 0 {
		for _, file := range input.ExpectedFiles {
			_, exists := paths[path.Join(wrapped, file)]
			if !exists {
				return release.Archive{}, errors.New("dist artifact files do not match published archive members")
			}
		}
	}

	var binaries []string
	if len(input.BinaryPaths) == 0 {
		for name, arch := range elfMembers {
			if arch == input.Architecture {
				binaries = append(binaries, name)
			}
		}
		if len(binaries) != 1 {
			return release.Archive{}, errors.New("archive does not identify exactly one executable for its architecture; supply explicit binary paths")
		}
	} else {
		strip := input.StripBinaryDirectory != nil && *input.StripBinaryDirectory
		for _, binary := range input.BinaryPaths {
			wanted := BinaryPath(binary, strip)
			if base := path.Base(wanted); input.StripBinaryDirectory == nil && base != wanted && elfMembers[base] == input.Architecture {
				if elfMembers[wanted] == input.Architecture {
					return release.Archive{}, errors.New("configured executable matches both the original and stripped paths; specify the archive layout")
				}
				wanted = base
			}
			if elfMembers[wanted] != input.Architecture {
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
		ID: input.ID, Name: input.Name, URL: input.URL,
		GOOS: "linux", GOARCH: input.Architecture, Variant: input.Variant, WrappedIn: wrapped, Size: int64(len(data)),
		Hashes:  hashes,
		Members: names, Binaries: slices.Compact(binaries),
	}, nil
}

func BinaryPath(name string, strip bool) string {
	name = strings.TrimPrefix(name, "./")
	if strip {
		return path.Base(name)
	}
	return name
}

func NormalizedBinaryPaths(names []string, strip bool) []string {
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, BinaryPath(name, strip))
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func ValidMember(name string) bool {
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

