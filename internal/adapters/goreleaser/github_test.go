package goreleaser

import (
	"io"
	"net/http"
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
