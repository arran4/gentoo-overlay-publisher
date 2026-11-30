package goreleaser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// GitHub accesses published releases and immutable content in one verified
// producer repository. Token is used only for the GitHub API.
type GitHub struct {
	Repository string
	Token      string
	Client     *http.Client
}

type githubRelease struct {
	Tag         string     `json:"tag_name"`
	URL         string     `json:"html_url"`
	Draft       bool       `json:"draft"`
	Prerelease  bool       `json:"prerelease"`
	PublishedAt *time.Time `json:"published_at"`
	Assets      []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func (g GitHub) ByTag(ctx context.Context, repo, tag string) (Published, error) {
	if !validTag(tag) {
		return Published{}, errors.New("invalid release tag")
	}
	var data githubRelease
	if _, err := g.get(ctx, repo, "releases/tags/"+url.PathEscape(tag), &data); err != nil {
		return Published{}, err
	}
	if data.Tag != tag {
		return Published{}, errors.New("GitHub release tag differs from the requested tag")
	}
	return g.release(ctx, repo, data)
}

func (g GitHub) Latest(ctx context.Context, repo string, prerelease bool) (Published, error) {
	var selected githubRelease
	if !prerelease {
		if _, err := g.get(ctx, repo, "releases/latest", &selected); err != nil {
			return Published{}, err
		}
		return g.release(ctx, repo, selected)
	}

	for page := 1; ; page++ {
		var data []githubRelease
		headers, err := g.get(ctx, repo, "releases?per_page=100&page="+strconv.Itoa(page), &data)
		if err != nil {
			return Published{}, err
		}
		for _, item := range data {
			if item.Draft || item.PublishedAt == nil {
				continue
			}
			if selected.PublishedAt == nil || item.PublishedAt.After(*selected.PublishedAt) {
				selected = item
			}
		}
		more, err := nextReleasePage(headers, page+1)
		if err != nil {
			return Published{}, err
		}
		if !more {
			break
		}
	}
	return g.release(ctx, repo, selected)
}

var nextReleaseLink = regexp.MustCompile(`<([^>]*)>[ \t]*;[ \t]*rel=(?:"next"|next)(?:[ \t]*[,;]|[ \t]*$)`)

func nextReleasePage(headers http.Header, expected int) (bool, error) {
	links := nextReleaseLink.FindAllStringSubmatch(strings.Join(headers.Values("Link"), ","), -1)
	if len(links) == 0 {
		return false, nil
	}
	// GitHub's next link can use a numeric repository path. Verify forward
	// progress, then construct the request from the already verified repo.
	next, err := url.Parse(links[0][1])
	if len(links) != 1 || err != nil || next.Scheme != "https" || next.Host != "api.github.com" || next.User != nil ||
		next.Query().Get("page") != strconv.Itoa(expected) {
		return false, githubInvalidReleasePagination
	}
	return true, nil
}

type gitObject struct {
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

func (g GitHub) release(ctx context.Context, repo string, data githubRelease) (Published, error) {
	if !validTag(data.Tag) || data.Draft || data.PublishedAt == nil {
		return Published{}, errors.New("release is unpublished or lacks a usable tag")
	}
	if !validReleaseURL(data.URL, repo, data.Tag) {
		return Published{}, errors.New("release URL does not match its repository and tag")
	}

	var ref struct {
		Ref    string    `json:"ref"`
		Object gitObject `json:"object"`
	}
	if _, err := g.get(ctx, repo, "git/ref/tags/"+url.PathEscape(data.Tag), &ref); err != nil {
		return Published{}, err
	}
	if ref.Ref != "refs/tags/"+data.Tag {
		return Published{}, errors.New("release tag ref does not match")
	}
	object := ref.Object
	seen := make(map[string]bool)
	for object.Type == "tag" {
		if !commitID.MatchString(object.SHA) || len(seen) >= 16 || seen[object.SHA] {
			return Published{}, errors.New("invalid annotated release tag chain")
		}
		seen[object.SHA] = true
		var tag struct {
			Object gitObject `json:"object"`
		}
		if _, err := g.get(ctx, repo, "git/tags/"+object.SHA, &tag); err != nil {
			return Published{}, err
		}
		object = tag.Object
	}
	if object.Type != "commit" || !commitID.MatchString(object.SHA) {
		return Published{}, errors.New("release tag does not identify a commit")
	}

	result := Published{Repository: repo, Tag: data.Tag, Commit: object.SHA, URL: data.URL,
		Published: true, Prerelease: data.Prerelease}
	for _, asset := range data.Assets {
		result.Assets = append(result.Assets, Asset{Name: asset.Name, URL: asset.URL, Size: asset.Size, Digest: asset.Digest})
	}
	return result, nil
}

func (g GitHub) ReadReleaseFile(ctx context.Context, commit, name string) (SourceFile, error) {
	if !commitID.MatchString(commit) || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00\r\n") {
		return SourceFile{}, errors.New("invalid release commit or source file path")
	}
	pieces := strings.Split(name, "/")
	for i := range pieces {
		pieces[i] = url.PathEscape(pieces[i])
	}
	var response struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Content  []byte `json:"content"`
		Path     string `json:"path"`
	}
	if _, err := g.get(ctx, g.Repository, "contents/"+strings.Join(pieces, "/")+"?ref="+commit, &response); err != nil {
		return SourceFile{}, err
	}
	if response.Type != "file" || response.Encoding != "base64" || response.Path != name {
		return SourceFile{}, errors.New("source response did not contain the requested regular file")
	}
	return SourceFile{Commit: commit, Data: response.Content}, nil
}

const maxAPIResponse = 16 << 20

func (g GitHub) get(ctx context.Context, repo, endpoint string, result any) (http.Header, error) {
	if !repoPattern.MatchString(repo) || strings.Contains(repo, "..") ||
		g.Repository != "" && !strings.EqualFold(g.Repository, repo) {
		return nil, errors.New("API access must use the verified producer repository")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+repo+"/"+endpoint, nil)
	if err != nil {
		return nil, errors.New("could not build GitHub API request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if g.Token != "" {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	client := http.Client{Timeout: 30 * time.Second}
	if g.Client != nil {
		client = *g.Client
	}
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("GitHub API request failed")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, fs.ErrNotExist
	case http.StatusUnauthorized:
		return nil, githubAuthenticationFailed
	case http.StatusTooManyRequests:
		return nil, githubRateLimited
	case http.StatusForbidden:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" {
			return nil, githubRateLimited
		}
		// GitHub can signal a secondary limit in the message alone. Use a
		// bounded portion for classification and keep it out of diagnostics.
		var failure struct {
			Message string `json:"message"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure) == nil &&
			strings.Contains(strings.ToLower(failure.Message), "secondary rate limit") {
			return nil, githubRateLimited
		}
		return nil, githubAccessDenied
	default:
		return nil, fmt.Errorf("GitHub API returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse+1))
	if err != nil || len(body) > maxAPIResponse || json.Unmarshal(body, result) != nil {
		return nil, errors.New("invalid or incomplete GitHub API response")
	}
	return resp.Header, nil
}

type githubReadDiagnostic string

const (
	githubRateLimited              githubReadDiagnostic = "GitHub API rate limit reached. Retry after the limit resets. For unauthenticated reads, use GENTOO_SOURCE_TOKEN or the Action's source-token input"
	githubAuthenticationFailed     githubReadDiagnostic = "GitHub API authentication failed. Check that the source token is valid"
	githubAccessDenied             githubReadDiagnostic = "GitHub API denied access. Check that the source token can read the producer repository"
	githubInvalidReleasePagination githubReadDiagnostic = "GitHub release pagination could not be verified. Specify an explicit release tag"
)

func (d githubReadDiagnostic) Error() string { return string(d) }

// Source readers may return server details or credentials. Expose only the
// fixed GitHub diagnostics and keep the original read operation in the message.
func sourceReadFailure(operation string, cause error) error {
	var diagnostic githubReadDiagnostic
	errors.As(cause, &diagnostic)
	switch diagnostic {
	case githubRateLimited, githubAuthenticationFailed, githubAccessDenied, githubInvalidReleasePagination:
		return fmt.Errorf("%s. %w", operation, diagnostic)
	default:
		return errors.New(operation)
	}
}
