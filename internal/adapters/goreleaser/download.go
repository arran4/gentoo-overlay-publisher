package goreleaser

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/arran4/gentoo-overlay-publisher/release"
)

func validAssetURL(identity release.Identity, asset Asset) bool {
	u, err := url.Parse(asset.URL)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.RawQuery != "" ||
		u.Fragment != "" || u.User != nil || !archiveName.MatchString(asset.Name) {
		return false
	}
	prefix := "/" + identity.Repository + "/releases/download/"
	return strings.HasPrefix(strings.ToLower(u.Path), strings.ToLower(prefix)) &&
		u.Path[len(prefix):] == identity.Tag+"/"+asset.Name
}

// DownloadReleaseAsset fetches the public URL anonymously. Only GitHub's
// verified asset CDN destinations are allowed on redirects.
func (g GitHub) DownloadReleaseAsset(ctx context.Context, identity release.Identity, asset Asset) ([]byte, error) {
	if !validAssetURL(identity, asset) || (g.Repository != "" && !strings.EqualFold(g.Repository, identity.Repository)) {
		return nil, errors.New("untrusted published download URL")
	}
	if asset.Size <= 0 || asset.Size > maxArchiveSize {
		return nil, errors.New("asset size is zero or exceeds the download limit")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", asset.URL, nil)
	if err != nil {
		return nil, errors.New("could not create published download request")
	}
	client := http.Client{Timeout: 2 * time.Minute}
	if g.Client != nil {
		client = *g.Client
	}
	client.Jar = nil
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Referer")
		if len(via) > 3 || req.URL.Scheme != "https" || req.URL.User != nil ||
			req.URL.Host != "release-assets.githubusercontent.com" && req.URL.Host != "objects.githubusercontent.com" {
			return errors.New("untrusted GitHub release download redirect")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("public release asset download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("release asset requires authentication or is unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, asset.Size+1))
	if err != nil || int64(len(data)) != asset.Size {
		return nil, errors.New("download size differs from published release asset")
	}
	return data, nil
}

type publishedChecksum struct {
	algorithm string
	digest    string
}

type releaseChecksums struct {
	identity  release.Identity
	hints     Hints
	assets    map[string]Asset
	aggregate map[string]string
}

func (checksums *releaseChecksums) forArchive(ctx context.Context, reader AssetReader, name string) (publishedChecksum, error) {
	hint := checksums.hints.Checksum
	if hint.Disable {
		return publishedChecksum{}, errors.New("GoReleaser checksums are disabled and the release archive has no GitHub asset digest")
	}
	algorithm := hint.Algorithm
	if algorithm == "" {
		algorithm = "sha256"
	}
	var size int
	switch algorithm {
	case "sha256":
		size = sha256.Size
	case "sha512", "blake2b":
		size = sha512.Size
	default:
		return publishedChecksum{}, errors.New("unsupported GoReleaser checksum algorithm; use SHA256, SHA512, BLAKE2b or a GitHub asset digest")
	}
	if hint.Split || checksums.aggregate == nil {
		data, err := checksums.read(ctx, reader, name, algorithm)
		if err != nil {
			return publishedChecksum{}, err
		}
		if hint.Split {
			digest := strings.TrimSpace(string(data))
			if !validChecksum(digest, size) {
				return publishedChecksum{}, errors.New("invalid published split checksum")
			}
			return publishedChecksum{strings.ToUpper(algorithm), digest}, nil
		}
		checksums.aggregate, err = parseChecksumList(data, size)
		if err != nil {
			return publishedChecksum{}, err
		}
	}
	digest := checksums.aggregate[name]
	if digest == "" {
		return publishedChecksum{}, errors.New("published checksum asset does not cover the selected archive")
	}
	return publishedChecksum{strings.ToUpper(algorithm), digest}, nil
}

func (checksums *releaseChecksums) read(ctx context.Context, reader AssetReader, archive, algorithm string) ([]byte, error) {
	hint := checksums.hints.Checksum
	project := checksums.hints.releaseProjectName(checksums.identity.Repository)
	name := project + "_" + checksums.identity.Version + "_checksums.txt"
	if hint.Split {
		name = archive + "." + algorithm
	}
	if hint.NameTemplate != "" {
		values := map[string]string{"ProjectName": project, "Version": checksums.identity.Version, "Tag": checksums.identity.Tag}
		if hint.Split {
			values["ArtifactName"], values["Algorithm"] = archive, algorithm
		}
		var err error
		name, err = archiveTemplate(hint.NameTemplate, values)
		if err != nil || !archiveName.MatchString(name) {
			return nil, errors.New("unsupported GoReleaser checksum name template; use a literal or supported placeholders")
		}
	}
	checksumFile := checksums.assets[name]
	if checksumFile.Name == "" && !hint.Split && hint.NameTemplate == "" {
		for name, asset := range checksums.assets {
			if name != "checksums.txt" && !strings.HasSuffix(name, "_checksums.txt") {
				continue
			}
			if checksumFile.Name != "" {
				return nil, errors.New("release publishes multiple candidate checksum files")
			}
			checksumFile = asset
		}
	}
	if checksumFile.Name == "" || !validAssetURL(checksums.identity, checksumFile) || checksumFile.Size <= 0 || checksumFile.Size > 2<<20 {
		return nil, errors.New("release has no verified checksum file for the selected archive")
	}
	data, err := reader.DownloadReleaseAsset(ctx, checksums.identity, checksumFile)
	if err != nil || int64(len(data)) != checksumFile.Size {
		return nil, errors.New("could not read published checksums")
	}
	if checksumFile.Digest != "" {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(checksumFile.Digest, "sha256:"+hex.EncodeToString(sum[:])) {
			return nil, errors.New("published checksum file digest does not match the download")
		}
	}
	return data, nil
}

func parseChecksumList(data []byte, size int) (map[string]string, error) {
	result := make(map[string]string)
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, errors.New("invalid format in published checksums")
		}
		name := strings.TrimPrefix(fields[1], "*")
		if !validChecksum(fields[0], size) || !archiveName.MatchString(name) || result[name] != "" {
			return nil, errors.New("invalid or duplicate entry in published checksums")
		}
		result[name] = fields[0]
	}
	return result, nil
}

func validChecksum(digest string, size int) bool {
	if len(digest) != hex.EncodedLen(size) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}
