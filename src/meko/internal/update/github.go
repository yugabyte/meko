// Package update finds, installs and rolls back Meko's releases, and finds extensions' releases.
//
// A release install lives in an app folder (~/.local/share/meko/app, or $XDG_DATA_HOME/meko/app),
// outside the data folder: one folder per
// version, app/current pointing at the one in use, and ~/.local/bin/meko pointing at
// app/current/bin/meko. Updating stages the new version beside the others, checks that its binary
// runs here, records update-pending.json and repoints app/current; the service manager then starts
// the new version. A version that fails to start three times is rolled back (pending.go).
package update

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultRepo is where Meko's and Kode's releases are published.
const DefaultRepo = "yugabyte/meko"

// Release is one GitHub release.
type Release struct {
	Tag        string  `json:"tag_name"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	URL        string  `json:"html_url"`
	Assets     []Asset `json:"assets"`
}

// Asset is a file attached to a release.
type Asset struct {
	Name       string `json:"name"`
	URL        string `json:"url"`                  // the API's URL: needs a token on a private repo
	BrowserURL string `json:"browser_download_url"` // works without one on a public repo
}

// Asset returns the asset by name.
func (r Release) Asset(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return Asset{}, false
}

// Client reads a repo's releases from GitHub's API.
type Client struct {
	Repo  string
	Token string // GitHub token; empty works only for a public repo
	// TokenSource, when set, gives Token again at each Releases, so signing in again (gh auth
	// login) reaches a long-running server's checks without a restart. NewClient sets it.
	TokenSource func() string
	API         string // https://api.github.com; tests point it elsewhere
	HTTP        *http.Client
	// AllowUnsigned stages a release whose SHA256SUMS isn't signed by one of Keys (no
	// SHA256SUMS.sig, or only lines by other keys), telling Notice, instead of refusing it:
	// [update] require_signature = false. A signature that doesn't verify is refused either way.
	AllowUnsigned bool
	// Keys are the public keys a release's SHA256SUMS.sig is checked with; nil is Meko's own
	// (keys/*.pub). Tests set their own.
	Keys []ed25519.PublicKey
	// Notice is told, once Stage has staged it, of a release staged without a signature check; nil
	// drops it.
	Notice func(string)

	mu sync.Mutex // guards Token, which Releases and a refused token change
}

// NewClient is a client for repo, signed in with GITHUB_TOKEN or else gh's token, if either is
// there. Without one it works only on a public repo, within GitHub's limit of 60 API calls an hour.
func NewClient(repo string) *Client {
	if repo == "" {
		repo = DefaultRepo
	}
	return &Client{Repo: repo, Token: githubToken(), TokenSource: githubToken, API: "https://api.github.com",
		HTTP: &http.Client{Timeout: 10 * time.Minute}}
}

// githubToken is GITHUB_TOKEN, or the token gh is signed in with. A service starts with a short
// PATH, so gh is also looked for where Homebrew and gh's own installs put it.
func githubToken() string {
	if t := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); t != "" {
		return t
	}
	gh, err := exec.LookPath("gh")
	if err != nil {
		home, _ := os.UserHomeDir()
		for _, p := range []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh", filepath.Join(home, ".local", "bin", "gh")} {
			if _, serr := os.Stat(p); serr == nil {
				gh = p
				break
			}
		}
	}
	if gh == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, gh, "auth", "token").Output() //nolint:gosec // G204: gh, found above
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (c *Client) token() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Token
}

// dropToken forgets a token GitHub refused, unless another call has changed it meanwhile.
func (c *Client) dropToken(refused string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Token == refused {
		c.Token = ""
	}
}

// get fetches url. A token GitHub refuses (a 401: expired, revoked, or gh's keyring token after its
// sign-in lapsed) is dropped and the call made once more without one, which a public repo answers:
// GitHub refuses a bad token even where no token is needed.
func (c *Client) get(ctx context.Context, url, accept string) (*http.Response, error) {
	tok := c.token()
	resp, err := c.do(ctx, url, accept, tok)
	if err != nil {
		return nil, err
	}
	refused := tok != "" && resp.StatusCode == http.StatusUnauthorized
	if refused {
		_ = resp.Body.Close()
		c.dropToken(tok)
		if resp, err = c.do(ctx, url, accept, ""); err != nil {
			return nil, err
		}
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		hint := ""
		switch {
		case refused:
			hint = ". GitHub refused the token from GITHUB_TOKEN or gh: sign in again with gh auth login, or fix GITHUB_TOKEN"
		case tok == "":
			hint = tokenlessHint(resp)
		}
		return nil, fmt.Errorf("GitHub returned %s for %s%s", resp.Status, url, hint)
	}
	return resp, nil
}

func (c *Client) do(ctx context.Context, url, accept, tok string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "meko-updater")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	return c.HTTP.Do(req) //nolint:gosec // G704: GitHub's API and its asset URLs
}

// tokenlessHint says what GitHub refusing a call with no token means: its limit of 60 API calls an
// hour is spent (a 429, or a 403 with X-RateLimit-Remaining 0), or the repo is private, which GitHub
// hides behind a 401, 403 or 404 from anyone not signed in. The header alone isn't enough: GitHub
// sends it as 0 on the call that spends the last one too, which gets its usual answer.
func tokenlessHint(resp *http.Response) string {
	signIn := "sign in with gh auth login, or set GITHUB_TOKEN"
	spent := resp.Header.Get("X-RateLimit-Remaining") == "0"
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden && spent {
		when := "within the hour"
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			when = "after " + time.Unix(reset, 0).Local().Format("15:04")
		}
		return ". GitHub allows 60 calls an hour without a token and they're spent: try again " + when + ", or " + signIn
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return ". If the repo is private, " + signIn
	}
	return ""
}

// Releases lists the repo's newest 100 releases, first taking the token again from TokenSource.
func (c *Client) Releases(ctx context.Context) ([]Release, error) {
	if c.TokenSource != nil {
		tok := c.TokenSource()
		c.mu.Lock()
		c.Token = tok
		c.mu.Unlock()
	}
	resp, err := c.get(ctx, fmt.Sprintf("%s/repos/%s/releases?per_page=100", c.API, c.Repo), "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out []Release
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("unexpected reply listing %s's releases: %w", c.Repo, err)
	}
	return out, nil
}

// maxDownload bounds an asset's size.
const maxDownload = 1 << 30

// Download saves an asset to dest.
func (c *Client) Download(ctx context.Context, a Asset, dest string) error {
	url, accept := a.BrowserURL, "application/octet-stream"
	if c.token() != "" && a.URL != "" {
		url = a.URL // GitHub redirects to the file; the token isn't sent on to another host
	}
	resp, err := c.get(ctx, url, accept)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // G304: a path we chose
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxDownload+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxDownload {
		err = errors.New("the download is larger than 1 GiB")
	}
	if err != nil {
		return fmt.Errorf("downloading %s: %w", a.Name, err)
	}
	return nil
}
