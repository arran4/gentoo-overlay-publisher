package goreleaser

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"

	"github.com/arran4/gentoo-overlay-publisher/release"
	"github.com/arran4/gentoo-overlay-publisher/release/archive"
)

const maxArchiveSize = archive.MaxSize

func inspectArchive(input archiveInput, data []byte) (release.Archive, error) {
	options := archive.Options{
		ID: input.id, Name: input.asset.Name, URL: input.asset.URL,
		Architecture: input.arch, Variant: input.arm, Format: input.format,
		Wrapper: input.wrapped, Size: input.asset.Size, Digest: input.asset.Digest,
		ChecksumAlgorithm: input.checksum.algorithm, Checksum: input.checksum.digest,
		BinaryPaths: input.bins, StripBinaryDirectory: input.stripBinaryDirectory,
	}
	if input.indexed != nil {
		options.ExpectedFiles = input.indexed.Extra.Files
	}
	return archive.InspectBytes(data, options)
}

func normalizedBinaryPaths(names []string, strip bool) []string {
	return archive.NormalizedBinaryPaths(names, strip)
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
	if err != nil || !archive.ValidMember(relative) || path.Base(relative) != item.Name {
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
