package archive_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/release/archive"
)

func TestInspectProviderNeutral(t *testing.T) {
	for _, tc := range []struct {
		name, member string
		wantError    bool
	}{
		{"wrapped", "release/app", false},
		{"escape", "../app", true},
		{"wrong wrapper", "elsewhere/app", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			elf := make([]byte, 64)
			copy(elf, "\x7fELF")
			elf[4], elf[5], elf[6] = 2, 1, 1
			binary.LittleEndian.PutUint16(elf[16:], 2)
			binary.LittleEndian.PutUint16(elf[18:], 62)
			if err := tw.WriteHeader(&tar.Header{Name: tc.member, Mode: 0755, Size: int64(len(elf))}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(elf); err != nil {
				t.Fatal(err)
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(buf.Bytes())
			opts := archive.Options{ID: "cli", Name: "app.tar.gz", URL: "https://example.invalid/app.tar.gz", Format: "tar.gz", Architecture: "amd64", Wrapper: "release", Size: int64(buf.Len()), Digest: "sha256:" + hex.EncodeToString(sum[:]), BinaryPaths: []string{"app"}}
			got, err := archive.Inspect(bytes.NewReader(buf.Bytes()), opts)
			if tc.wantError {
				if err == nil {
					t.Fatal("expected unsafe archive rejection")
				}
				return
			}
			if err != nil || len(got.Binaries) != 1 || got.Binaries[0] != "app" {
				t.Fatalf("archive: %+v, error: %v", got, err)
			}
			opts.Digest = "sha256:bad"
			if _, err := archive.InspectBytes(buf.Bytes(), opts); err == nil {
				t.Fatal("accepted bad digest")
			}
		})
	}
}
