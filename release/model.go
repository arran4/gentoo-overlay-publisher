// Package release describes already published artifacts independently of the
// tool that built the binaries or the service that hosts them.
package release

// Identity records the published release selected by a provider. Tag is the
// producer's Git tag. Version is the producer's version before Gentoo conversion.
type Identity struct {
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	Version    string `json:"version"`
	Commit     string `json:"commit"`
	URL        string `json:"url"`
	Prerelease bool   `json:"prerelease"`
	Source     string `json:"source"`
}

// Archive describes a verified, downloadable binary archive. The adapter
// validates the URL, hashes and archive members before returning this value.
type Archive struct {
	ID           string
	Name         string
	URL          string
	GOOS         string
	GOARCH       string
	Variant      string
	Architecture string
	WrappedIn    string
	Size         int64
	Hashes       map[string]string
	Members      []string
	Binaries     []string
}

// Release is the checked identity and corresponding archives consumed by the
// ebuild generator. It carries no API clients, credentials or build settings.
type Release struct {
	Identity Identity
	Archives []Archive
}
