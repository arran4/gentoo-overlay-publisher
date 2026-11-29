package goreleaser

import (
	"context"
	"crypto/sha256"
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

func releaseChecksums(ctx context.Context, reader AssetReader, identity release.Identity, assets map[string]Asset) (map[string]string, error) {
	var checksumFile Asset
	for name, asset := range assets {
		if name != "checksums.txt" && !strings.HasSuffix(name, "_checksums.txt") {
			continue
		}
		if checksumFile.Name != "" {
			return nil, errors.New("release publishes multiple candidate checksum files")
		}
		checksumFile = asset
	}
	if checksumFile.Name == "" || !validAssetURL(identity, checksumFile) || checksumFile.Size <= 0 || checksumFile.Size > 2<<20 {
		return nil, errors.New("release has no verified SHA256 asset digest or checksum file")
	}
	data, err := reader.DownloadReleaseAsset(ctx, identity, checksumFile)
	if err != nil || int64(len(data)) != checksumFile.Size {
		return nil, errors.New("could not read published SHA256 checksums")
	}
	if checksumFile.Digest != "" {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(checksumFile.Digest, "sha256:"+hex.EncodeToString(sum[:])) {
			return nil, errors.New("published checksum file digest does not match the download")
		}
	}
	result := make(map[string]string)
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, errors.New("invalid format in published SHA256 checksums")
		}
		name := strings.TrimPrefix(fields[1], "*")
		digest, err := hex.DecodeString(fields[0])
		if err != nil || len(digest) != sha256.Size || !archiveName.MatchString(name) || result[name] != "" {
			return nil, errors.New("invalid or duplicate entry in published SHA256 checksums")
		}
		result[name] = "sha256:" + strings.ToLower(fields[0])
	}
	return result, nil
}
