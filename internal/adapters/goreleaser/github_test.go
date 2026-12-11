package goreleaser

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type githubTestTransport func(*http.Request) (*http.Response, error)

func (f githubTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGitHubSourceReadDiagnostics(t *testing.T) {
	const token = "private-source-token"
	const privateText = "private-response-text"
	for _, tc := range []struct {
		name, message, want string
		status              int
		headers             http.Header
	}{
		{name: "primary rate limit", status: 403, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, want: "rate limit"},
		{name: "too many requests", status: 429, want: "rate limit"},
		{name: "secondary limit with retry header", status: 403, headers: http.Header{"Retry-After": {"60"}}, want: "rate limit"},
		{name: "secondary limit with message only", status: 403, message: "You have exceeded a secondary rate limit.", want: "rate limit"},
		{name: "expired token", status: 401, want: "authentication failed"},
		{name: "missing permissions", status: 403, want: "denied access"},
		{name: "unknown server failure", status: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads int
			source := GitHub{Repository: repo, Token: token, Client: &http.Client{Transport: githubTestTransport(func(req *http.Request) (*http.Response, error) {
				reads++
				if req.URL.Host != "api.github.com" || req.Header.Get("Authorization") != "Bearer "+token {
					t.Fatal("expected an authenticated GitHub API request")
				}
				return &http.Response{StatusCode: tc.status, Header: tc.headers, Body: io.NopCloser(strings.NewReader(
					`{"message":"` + tc.message + ` ` + privateText + `"}`,
				))}, nil
			})}}
			_, releaseErr := ResolveIdentity(t.Context(), source, IdentityHints{Repository: repo, ExplicitTag: tag})
			_, configErr := ReadConfig(t.Context(), source, commit, "auto")
			for stage, err := range map[string]error{"verify a published release": releaseErr, "read GoReleaser config": configErr} {
				if err == nil || !strings.Contains(err.Error(), stage) || !strings.Contains(err.Error(), tc.want) ||
					strings.Contains(err.Error(), privateText) || strings.Contains(err.Error(), token) {
					t.Errorf("%s returned %v, want a safe diagnostic containing %q", stage, err, tc.want)
				}
				if tc.want == "rate limit" && err != nil && !strings.Contains(err.Error(), "GENTOO_SOURCE_TOKEN") {
					t.Errorf("%s omitted guidance for an exhausted source quota", stage)
				}
			}
			if reads != 2 {
				t.Errorf("expected each read to stop immediately after the API failure, got %d API calls", reads)
			}
		})
	}
}

func TestGitHubMissingReleaseGuidanceAndConfigFallback(t *testing.T) {
	var reads int
	source := GitHub{Repository: repo, Client: &http.Client{Transport: githubTestTransport(func(req *http.Request) (*http.Response, error) {
		reads++
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	})}}
	_, err := ResolveIdentity(t.Context(), source, IdentityHints{Repository: repo, ExplicitTag: tag})
	if err == nil || !strings.Contains(err.Error(), "check the source repository, tag and source token access") {
		t.Fatalf("expected guidance for a missing or inaccessible published release, got %v", err)
	}
	got, err := ReadConfig(t.Context(), source, commit, "auto")
	if err != nil || got.Path != "" || reads != 3 {
		t.Fatalf("expected two missing config files to permit fallback, got %v after %d total reads, error %v", got.Path, reads, err)
	}
}

func TestGitHubLatestReleaseSelection(t *testing.T) {
	const stable = "v1.2.3"
	const prerelease = "v1.3.0-rc1"
	const prefix = "/repos/" + repo
	const next = `<https://api.github.com/repositories/42/releases?per_page=100&page=2>; rel="next"`
	const token = "source-token-for-pagination-test"
	releaseJSON := func(tag, published string, draft, pre string) string {
		return `{"tag_name":"` + tag + `","html_url":"https://github.com/` + repo + `/releases/tag/` + tag +
			`","draft":` + draft + `,"prerelease":` + pre + `,"published_at":` + published +
			`,"assets":[{"name":"asset.tar.gz"}]}`
	}
	for _, tc := range []struct {
		name, firstLink, wantTag, wantError string
		includePrereleases                  bool
		lastStatus                          int
		wantRequests                        []string
	}{
		{name: "stable uses GitHub's latest endpoint", wantTag: stable, wantRequests: []string{"/releases/latest", "/git/ref/tags/" + stable}},
		{name: "prerelease inclusion can still choose stable", includePrereleases: true,
			wantTag: stable, wantRequests: []string{"/releases?page=1", "/git/ref/tags/" + stable}},
		{name: "newest published release is on a later page", includePrereleases: true, firstLink: next, lastStatus: http.StatusOK,
			wantTag: prerelease, wantRequests: []string{"/releases?page=1", "/releases?page=2", "/git/ref/tags/" + prerelease}},
		{name: "later quota failure does not accept the earlier candidate", includePrereleases: true, firstLink: next,
			lastStatus: http.StatusTooManyRequests, wantError: "rate limit", wantRequests: []string{"/releases?page=1", "/releases?page=2"}},
		{name: "repeated page is rejected", includePrereleases: true,
			firstLink: `<https://api.github.com/repositories/42/releases?per_page=100&page=1>; rel="next"`,
			wantError: "Specify an explicit release tag", wantRequests: []string{"/releases?page=1"}},
		{name: "untrusted pagination host is rejected", includePrereleases: true,
			firstLink: `<https://example.test/releases?page=2>; rel="next"`,
			wantError: "Specify an explicit release tag", wantRequests: []string{"/releases?page=1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			source := GitHub{Repository: repo, Token: token, Client: &http.Client{Transport: githubTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "api.github.com" || !strings.HasPrefix(req.URL.Path, prefix+"/") {
					t.Fatal("request left the verified producer's API endpoint")
				}
				if req.Header.Get("Authorization") != "Bearer "+token {
					t.Fatal("expected authentication on the verified API endpoint")
				}
				path := strings.TrimPrefix(req.URL.Path, prefix)
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
				var body string
				switch {
				case path == "/releases/latest":
					body = releaseJSON(stable, `"2026-10-01T00:00:00Z"`, "false", "false")
				case path == "/releases":
					if req.URL.Query().Get("per_page") != "100" {
						t.Fatal("expected a 100-entry release page")
					}
					page := req.URL.Query().Get("page")
					path += "?page=" + page
					switch page {
					case "1":
						resp.Header.Add("Link", `<https://api.github.com/repositories/42/releases?page=2>; rel="last"`)
						resp.Header.Add("Link", tc.firstLink)
						body = `[` + releaseJSON(stable, `"2026-10-01T00:00:00Z"`, "false", "false") + `,` +
							releaseJSON("v2.0.0", `"2026-10-20T00:00:00Z"`, "true", "false") + `,` +
							releaseJSON("v3.0.0", `null`, "false", "false") + `]`
					case "2":
						resp.StatusCode = tc.lastStatus
						resp.Header.Add("Link", `<https://api.github.com/repositories/42/releases?page=1>; rel="prev"`)
						body = `[` + releaseJSON(prerelease, `"2026-10-10T00:00:00Z"`, "false", "true") + `]`
					default:
						t.Fatalf("unexpected list page %s", page)
					}
				case strings.HasPrefix(path, "/git/ref/tags/"):
					ref := strings.TrimPrefix(path, "/git/ref/tags/")
					body = `{"ref":"refs/tags/` + ref + `","object":{"type":"commit","sha":"` + commit + `"}}`
				default:
					t.Fatalf("unexpected endpoint %s", path)
				}
				requests = append(requests, path)
				resp.Body = io.NopCloser(strings.NewReader(body))
				return resp, nil
			})}}
			got, err := ResolveIdentity(t.Context(), source, IdentityHints{Repository: repo, ExplicitTag: "latest", LatestPrerelease: tc.includePrereleases})
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || got.Identity.Tag != "" {
					t.Errorf("result = %+v, error = %v, want an empty result and %q", got, err, tc.wantError)
				}
			} else if err != nil || got.Identity.Tag != tc.wantTag || got.Identity.Prerelease != (tc.wantTag == prerelease) || len(got.Warnings) != 1 {
				t.Errorf("result = %+v, error = %v, want %s with a latest warning", got, err, tc.wantTag)
			}
			if !slices.Equal(requests, tc.wantRequests) {
				t.Errorf("requests = %v, want %v", requests, tc.wantRequests)
			}
		})
	}
}
