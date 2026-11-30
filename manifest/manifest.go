// Package manifest parses and hashes Gentoo package Manifest records.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/blake2b"
)

type ManifestRecord struct {
	Type   string
	Name   string
	Size   int64
	Hashes map[string]string
}

// Manifest models package records independently of repository I/O. Thin
// manifests contain only DIST records; thick manifests additionally require
// every retained EBUILD, AUX, and MISC file to be supplied by RepositoryState.
type Manifest struct {
	records []ManifestRecord
}

func ParseManifest(content []byte) (*Manifest, error) {
	manifest := &Manifest{}
	seen := make(map[[2]string]bool)
	for line := range strings.Lines(string(content)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 3 || (len(fields)-3)%2 != 0 {
			return nil, fmt.Errorf("invalid Manifest record %q", strings.TrimSpace(line))
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("invalid Manifest size")
		}
		key := [2]string{fields[0], fields[1]}
		if seen[key] {
			return nil, fmt.Errorf("duplicate Manifest record")
		}
		seen[key] = true
		record := ManifestRecord{Type: fields[0], Name: fields[1], Size: size, Hashes: map[string]string{}}
		for i := 3; i < len(fields); i += 2 {
			algorithm := strings.ToUpper(fields[i])
			if _, duplicate := record.Hashes[algorithm]; duplicate {
				return nil, fmt.Errorf("duplicate Manifest hash")
			}
			record.Hashes[algorithm] = fields[i+1]
		}
		manifest.records = append(manifest.records, record)
	}
	return manifest, nil
}

func (m *Manifest) Records() []ManifestRecord {
	result := make([]ManifestRecord, 0, len(m.records))
	for _, record := range m.records {
		result = append(result, cloneManifestRecord(record))
	}
	return result
}

func (m *Manifest) Clone() *Manifest { return &Manifest{records: m.Records()} }

func (m *Manifest) Replace(record ManifestRecord) {
	m.Remove(record.Type, record.Name)
	m.records = append(m.records, cloneManifestRecord(record))
}

func (m *Manifest) ReplaceDist(record ManifestRecord)         { record.Type = "DIST"; m.Replace(record) }
func (m *Manifest) RemoveDist(name string)                    { m.Remove("DIST", name) }
func (m *Manifest) ReplacePackageFile(record ManifestRecord)  { m.Replace(record) }
func (m *Manifest) RemovePackageFile(recordType, name string) { m.Remove(recordType, name) }

func (m *Manifest) Remove(recordType, name string) {
	result := m.records[:0]
	for _, record := range m.records {
		if record.Type == recordType && record.Name == name {
			continue
		}
		result = append(result, record)
	}
	m.records = result
}

func (m *Manifest) RemovePackageRecords() {
	result := m.records[:0]
	for _, record := range m.records {
		if record.Type == "EBUILD" || record.Type == "AUX" || record.Type == "MISC" {
			continue
		}
		result = append(result, record)
	}
	m.records = result
}

func (m *Manifest) Render() []byte {
	records := m.Records()
	slices.SortFunc(records, func(a, b ManifestRecord) int {
		if c := strings.Compare(a.Type, b.Type); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	var lines []string
	for _, record := range records {
		var line strings.Builder
		fmt.Fprintf(&line, "%s %s %d", record.Type, record.Name, record.Size)
		algorithms := make([]string, 0, len(record.Hashes))
		for algorithm := range record.Hashes {
			algorithms = append(algorithms, algorithm)
		}
		slices.Sort(algorithms)
		for _, algorithm := range algorithms {
			fmt.Fprintf(&line, " %s %s", algorithm, record.Hashes[algorithm])
		}
		lines = append(lines, line.String())
	}
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

type ManifestHasher struct {
	algorithms []string
}

func NewManifestHasher(algorithms []string) *ManifestHasher {
	normalized := make([]string, 0, len(algorithms))
	for _, algorithm := range algorithms {
		normalized = append(normalized, strings.ToUpper(algorithm))
	}
	return &ManifestHasher{algorithms: normalized}
}

func (h *ManifestHasher) HashBytes(recordType, name string, content []byte) (ManifestRecord, error) {
	return h.hash(recordType, name, int64(len(content)), bytes.NewReader(content))
}

// HashReader hashes verified input with no filesystem access.
func (h *ManifestHasher) HashReader(recordType, name string, size int64, reader io.Reader) (ManifestRecord, error) {
	return h.hash(recordType, name, size, reader)
}

func (h *ManifestHasher) hash(recordType, name string, size int64, reader io.Reader) (ManifestRecord, error) {
	hashes := map[string]hash.Hash{}
	var writers []io.Writer
	for _, algorithm := range h.algorithms {
		var sum hash.Hash
		switch algorithm {
		case "BLAKE2B":
			sum, _ = blake2b.New512(nil)
		case "SHA512":
			sum = sha512.New()
		case "SHA256":
			sum = sha256.New()
		default:
			return ManifestRecord{}, fmt.Errorf("unsupported manifest hash algorithm: %s", algorithm)
		}
		hashes[algorithm] = sum
		writers = append(writers, sum)
	}
	if len(writers) > 0 {
		n, err := io.Copy(io.MultiWriter(writers...), reader)
		if err != nil {
			return ManifestRecord{}, err
		}
		if n != size {
			return ManifestRecord{}, fmt.Errorf("input length does not match declared size")
		}
	}
	encoded := map[string]string{}
	for _, algorithm := range h.algorithms {
		encoded[algorithm] = hex.EncodeToString(hashes[algorithm].Sum(nil))
	}
	return ManifestRecord{Type: recordType, Name: name, Size: size, Hashes: encoded}, nil
}

func cloneManifestRecord(record ManifestRecord) ManifestRecord {
	record.Hashes = maps.Clone(record.Hashes)
	return record
}
