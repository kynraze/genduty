// Package release finds the newest published GenLayer node release.
package release

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The node's release bucket (the same source the official installer downloads from)
// and the validator changelog.
const (
	BucketList   = "https://storage.googleapis.com/storage/v1/b/gh-af/o?prefix=genlayer-node/bin/amd64/&delimiter=/"
	ChangelogURL = "https://docs.genlayer.com/validators/changelog.md"
)

var client = &http.Client{Timeout: 20 * time.Second}

func get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", url, res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 4<<20))
}

var versionDir = regexp.MustCompile(`/(v(\d+)\.(\d+)\.(\d+))/$`)

// Latest returns the highest vX.Y.Z among the bucket's release folders.
func Latest(ctx context.Context) (string, error) {
	body, err := get(ctx, BucketList)
	if err != nil {
		return "", err
	}
	var list struct {
		Prefixes []string `json:"prefixes"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return "", err
	}
	v := Highest(list.Prefixes)
	if v == "" {
		return "", fmt.Errorf("no release folders in the bucket listing")
	}
	return v, nil
}

// Highest picks the highest version from folder prefixes such as "genlayer-node/bin/amd64/v0.6.1/".
// Pre-release folders (v0.6.0-rc1) do not match and are ignored.
func Highest(prefixes []string) string {
	best := ""
	for _, p := range prefixes {
		if m := versionDir.FindStringSubmatch(p); m != nil && (best == "" || Compare(m[1], best) > 0) {
			best = m[1]
		}
	}
	return best
}

// Compare orders two vX.Y.Z versions; anything after a "-" is ignored.
func Compare(a, b string) int {
	pa, pb := parts(a), parts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func parts(v string) [3]int {
	var out [3]int
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	for i, s := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(s)
	}
	return out
}

// Notes returns the lead paragraph of a version's changelog section, or "" if it has none yet.
func Notes(ctx context.Context, version string) string {
	body, err := get(ctx, ChangelogURL)
	if err != nil {
		return ""
	}
	return Lead(string(body), version)
}

// Lead extracts the first paragraph under "## <version>" in the changelog markdown.
func Lead(md, version string) string {
	at := strings.Index(md, "\n## "+version+"\n")
	if at < 0 {
		return ""
	}
	rest := md[at+len("\n## "+version+"\n"):]
	rest = strings.TrimLeft(rest, "\n")
	if strings.HasPrefix(rest, "#") {
		return ""
	}
	for _, stop := range []string{"\n\n", "\n#"} {
		if i := strings.Index(rest, stop); i >= 0 {
			rest = rest[:i]
		}
	}
	return strings.TrimSpace(rest)
}
