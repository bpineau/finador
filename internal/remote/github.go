package remote

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// No X-GitHub-Api-Version header is sent, on purpose (decision D57): a pinned
// version answers 410 Gone once GitHub retires it, while an unversioned request
// moves to the oldest version still supported.
const (
	defaultBaseURL     = "https://api.github.com"
	defaultHTTPTimeout = 15 * time.Second
	retryWait          = 500 * time.Millisecond

	jsonMediaType = "application/vnd.github+json"
	// objectMediaType is the one JSON media type the Contents GET still serves
	// above 1 MB, with an empty content and encoding "none" (see Fetch).
	objectMediaType = "application/vnd.github.object+json"
)

// GitHubClient implements Backend via the GitHub Contents API.
// It requires no external dependencies beyond net/http.
type GitHubClient struct {
	Owner, Repo, Path, Branch, Token string
	HTTP                             *http.Client
	BaseURL                          string // default "https://api.github.com"; tests override
}

// NewGitHub creates a GitHubClient from a Config GitHub section and a PAT.
// Branch defaults to "master" when empty.
func NewGitHub(gh GitHub, token string) *GitHubClient {
	branch := gh.Branch
	if branch == "" {
		branch = "master"
	}
	return &GitHubClient{
		Owner:   gh.Owner,
		Repo:    gh.Repo,
		Path:    gh.Path,
		Branch:  branch,
		Token:   token,
		HTTP:    &http.Client{Timeout: defaultHTTPTimeout},
		BaseURL: defaultBaseURL,
	}
}

// Describe returns a human-readable identifier for this remote.
func (g *GitHubClient) Describe() string {
	return fmt.Sprintf("github:%s/%s/%s@%s", g.Owner, g.Repo, g.Path, g.Branch)
}

// contentsURL returns the API URL for this client's file. Each path segment is
// escaped on its own, so a space, '#' or '?' in a file name stays in the path.
func (g *GitHubClient) contentsURL() string {
	segments := strings.Split(g.Path, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return g.repoURL() + "/contents/" + strings.Join(segments, "/")
}

// repoURL returns the API URL for the repository metadata.
func (g *GitHubClient) repoURL() string {
	base := g.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	return fmt.Sprintf("%s/repos/%s/%s", base, url.PathEscape(g.Owner), url.PathEscape(g.Repo))
}

// CheckAccess verifies the token can reach the repository via a metadata GET -
// independent of whether the .fin file exists. nil on success; ErrRemoteAuth on
// 401/403/404 (GitHub returns 404 for a repo a token can't see); ErrOffline on
// transport errors. Used by `remote login` to validate the token immediately.
func (g *GitHubClient) CheckAccess(ctx context.Context) error {
	resp, err := g.doWithRetry(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, g.repoURL(), nil)
	})
	if err != nil {
		return err // ErrOffline
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return ErrRemoteAuth
	default:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("github repo check: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
}

// setHeaders adds the required GitHub API request headers, keeping an Accept
// the request builder chose.
func (g *GitHubClient) setHeaders(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+g.Token)
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", jsonMediaType)
	}
}

// doWithRetry executes req and retries once on 5xx or 429 with a short backoff.
// On transport errors (no response), it returns ErrOffline.
func (g *GitHubClient) doWithRetry(ctx context.Context, buildReq func() (*http.Request, error)) (*http.Response, error) {
	client := g.HTTP
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	for attempt := 0; ; attempt++ {
		req, err := buildReq()
		if err != nil {
			return nil, err
		}
		g.setHeaders(req)

		resp, err := client.Do(req)
		if err != nil {
			return nil, ErrOffline
		}

		retriable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		if retriable && attempt < 1 {
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(retryWait):
			}
			continue
		}
		return resp, nil
	}
}

// fetchResponse is the JSON shape shared by the Contents GET endpoint and the
// Git blobs endpoint.
type fetchResponse struct {
	Content  string `json:"content"` // base64, may contain \n
	SHA      string `json:"sha"`
	Encoding string `json:"encoding"` // "base64"; "none" when Contents omits a file above 1 MB
}

// Fetch downloads the file from GitHub and returns its decoded content and
// current SHA as Version. Returns ErrRemoteMissing on 404, ErrRemoteAuth on
// 401/403, ErrOffline on transport errors, and a descriptive error for other
// non-2xx statuses.
//
// Above 1 MB, Contents returns the metadata alone; the bytes are then read
// from the Git blob of that exact SHA, so a push landing between the two
// requests cannot pair new bytes with the old Version.
func (g *GitHubClient) Fetch(ctx context.Context) ([]byte, Version, error) {
	fr, err := g.getJSON(ctx, "github fetch", g.contentsURL()+"?ref="+url.QueryEscape(g.Branch), objectMediaType)
	if err != nil {
		return nil, "", err
	}
	if fr.Encoding == "none" {
		sha := fr.SHA
		fr, err = g.getJSON(ctx, "github blob", g.repoURL()+"/git/blobs/"+url.PathEscape(sha), jsonMediaType)
		if errors.Is(err, ErrRemoteMissing) {
			// The blob of a file Contents just listed: not a missing ledger,
			// which would license creating a new one beside it.
			return nil, "", fmt.Errorf("github blob %s: not found", sha)
		}
		if err != nil {
			return nil, "", err
		}
		if fr.SHA != sha {
			return nil, "", fmt.Errorf("github blob: got version %q, want %q", fr.SHA, sha)
		}
	}
	if fr.Encoding != "" && fr.Encoding != "base64" {
		return nil, "", fmt.Errorf("github fetch: unsupported content encoding %q", fr.Encoding)
	}

	// The base64 content may contain newlines; strip whitespace before decoding.
	clean := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' {
			return -1
		}
		return r
	}, fr.Content)
	data, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return nil, "", fmt.Errorf("github fetch: base64 decode: %w", err)
	}
	return data, Version(fr.SHA), nil
}

// getJSON GETs target with the given Accept and decodes a fetchResponse. The
// statuses map as in Fetch; what labels the errors.
func (g *GitHubClient) getJSON(ctx context.Context, what, target, accept string) (fetchResponse, error) {
	resp, err := g.doWithRetry(ctx, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", accept)
		return req, nil
	})
	if err != nil {
		return fetchResponse{}, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return fetchResponse{}, ErrRemoteMissing
	case http.StatusUnauthorized, http.StatusForbidden:
		return fetchResponse{}, ErrRemoteAuth
	default:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fetchResponse{}, fmt.Errorf("%s: HTTP %d: %s", what, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var fr fetchResponse
	if err := json.NewDecoder(resp.Body).Decode(&fr); err != nil {
		return fetchResponse{}, fmt.Errorf("%s: decode response: %w", what, err)
	}
	return fr, nil
}

// gitBlobVersion computes GitHub's Git object ID for a file so legacy state
// sidecars can verify their working copy without a network request.
func gitBlobVersion(data []byte) Version {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return Version(fmt.Sprintf("%x", h.Sum(nil)))
}

// pushRequest is the JSON body for the Contents PUT endpoint.
type pushRequest struct {
	Message string `json:"message"`
	Content string `json:"content"` // base64-encoded
	Branch  string `json:"branch"`
	SHA     string `json:"sha,omitempty"` // omitted when creating a new file
}

// pushResponse is the subset of the PUT response we care about.
type pushResponse struct {
	Content struct {
		SHA string `json:"sha"`
	} `json:"content"`
}

// Push uploads data to GitHub as a new commit with the given message. base
// must be the Version from the last Fetch; pass Version("") to create a new
// file. Returns the new SHA as Version. Returns ErrRemoteConflict on 409/422,
// ErrRemoteAuth on 401/403, ErrOffline on transport errors.
func (g *GitHubClient) Push(ctx context.Context, data []byte, base Version, message string) (Version, error) {
	target := g.contentsURL()

	body := pushRequest{
		Message: message,
		Content: base64.StdEncoding.EncodeToString(data),
		Branch:  g.Branch,
		SHA:     string(base),
	}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("github push: marshal request: %w", err)
	}

	resp, err := g.doWithRetry(ctx, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		// handled below
	case http.StatusConflict, http.StatusUnprocessableEntity:
		return "", ErrRemoteConflict
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", ErrRemoteAuth
	default:
		body2, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("github push: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body2)))
	}

	var pr pushResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return "", fmt.Errorf("github push: decode response: %w", err)
	}
	return Version(pr.Content.SHA), nil
}
