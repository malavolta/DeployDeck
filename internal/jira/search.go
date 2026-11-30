package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Issue search and project versions for the release board (jira-status,
// HU-023). Read-only, through the same hardened request as the rest of the
// client; what Jira returns (summaries, status and version names) is remote
// text the caller must sanitize before printing.

const (
	searchPath = "/rest/api/3/search/jql"
	// searchFields are the only issue fields asked for.
	searchFields = "summary,status,fixVersions"
	// searchBatchSize bounds both the keys of one JQL and maxResults, so a
	// batch normally fits one page.
	searchBatchSize = 100
	// maxSearchPages bounds the pages followed for one batch, so a server
	// that never ends a search cannot keep the client looping.
	maxSearchPages = 50

	versionsSuffix = "/versions"
	dateLayout     = "2006-01-02"
)

var errInvalidProjectKey = errors.New("jira: invalid project key")

// Issue is what the board keeps of a Jira issue.
type Issue struct {
	Key         string
	Summary     string
	Status      string
	FixVersions []string
}

// Issues returns the issues Jira knows among the keys <project>-<number>,
// indexed by key. Keys that Jira does not return (they do not exist, or the
// account cannot see them) are absent from the map.
//
// The JQL is built here, from a project key of the validated shape and from
// integers, never from caller-formatted keys: project must look like a
// project key (otherwise "jira: invalid project key" and no request), and
// numbers that are not positive are skipped. Numbers are de-duplicated and
// sent in ascending order, in batches of at most 100 keys; each batch
// follows nextPageToken until the response says isLast or has no token.
// Without any valid number the result is an empty map and nothing is sent.
//
// Only issues whose key was asked for are kept. 401 and 403 are
// ErrUnauthorized. Any error discards what was fetched so far.
func (c *Client) Issues(ctx context.Context, project string, numbers []int) (map[string]Issue, error) {
	if !projectKeyPattern.MatchString(project) {
		return nil, errInvalidProjectKey
	}

	wanted := make([]int, 0, len(numbers))
	for _, number := range numbers {
		if number > 0 {
			wanted = append(wanted, number)
		}
	}
	slices.Sort(wanted)
	wanted = slices.Compact(wanted)

	issues := make(map[string]Issue, len(wanted))
	for batch := range slices.Chunk(wanted, searchBatchSize) {
		keys := make([]string, len(batch))
		for i, number := range batch {
			keys[i] = project + "-" + strconv.Itoa(number)
		}
		if err := c.searchKeys(ctx, keys, issues); err != nil {
			return nil, err
		}
	}
	return issues, nil
}

// searchKeys runs one `key in (…)` search to its last page and adds the
// issues found to into. keys are trusted: Issues built them.
func (c *Client) searchKeys(ctx context.Context, keys []string, into map[string]Issue) error {
	query := url.Values{
		"jql":        {"key in (" + strings.Join(keys, ", ") + ")"},
		"fields":     {searchFields},
		"maxResults": {strconv.Itoa(searchBatchSize)},
	}

	for page := 0; page < maxSearchPages; page++ {
		status, body, err := c.getBare(ctx, searchPath, query.Encode())
		if err != nil {
			return err
		}
		if err := checkStatus(status, searchPath); err != nil {
			return err
		}

		// Issues is a pointer so that a 200 without an issues array (`{}`,
		// `null`, a login page) is malformed, never "zero issues".
		var decoded struct {
			Issues *[]struct {
				Key    string `json:"key"`
				Fields struct {
					Summary string `json:"summary"`
					Status  struct {
						Name string `json:"name"`
					} `json:"status"`
					FixVersions []struct {
						Name string `json:"name"`
					} `json:"fixVersions"`
				} `json:"fields"`
			} `json:"issues"`
			NextPageToken string `json:"nextPageToken"`
			IsLast        bool   `json:"isLast"`
		}
		// The decode error is dropped, never wrapped: it describes the
		// response body, which a hostile server controls.
		if json.Unmarshal(body, &decoded) != nil || decoded.Issues == nil {
			return fmt.Errorf("jira: malformed response from %s", searchPath)
		}

		for _, found := range *decoded.Issues {
			// A key that was not asked for is dropped, so a server cannot
			// add rows; the first answer for a key is the one kept.
			if !slices.Contains(keys, found.Key) {
				continue
			}
			if _, seen := into[found.Key]; seen {
				continue
			}
			issue := Issue{Key: found.Key, Summary: found.Fields.Summary, Status: found.Fields.Status.Name}
			for _, version := range found.Fields.FixVersions {
				issue.FixVersions = append(issue.FixVersions, version.Name)
			}
			into[found.Key] = issue
		}

		if decoded.IsLast || decoded.NextPageToken == "" {
			return nil
		}
		query.Set("nextPageToken", decoded.NextPageToken)
	}

	return fmt.Errorf("jira: search did not finish after %d pages", maxSearchPages)
}

// Version is a Jira project version (a release).
type Version struct {
	Name        string
	Released    bool
	Archived    bool
	ReleaseDate string // "" when Jira has none; otherwise as Jira sends it (YYYY-MM-DD)
}

// Versions returns the versions of project, in Jira's order, with
// GET /rest/api/3/project/<key>/versions. 401 and 403 are ErrUnauthorized;
// any other status but 200 (404 included) is an error naming the status. A
// key that is not shaped like a project key is refused without a request.
func (c *Client) Versions(ctx context.Context, project string) ([]Version, error) {
	if !projectKeyPattern.MatchString(project) {
		return nil, errInvalidProjectKey
	}
	versionsPath := projectPath + url.PathEscape(project) + versionsSuffix

	status, body, err := c.getBare(ctx, versionsPath, "")
	if err != nil {
		return nil, err
	}
	if err := checkStatus(status, versionsPath); err != nil {
		return nil, err
	}

	var decoded []struct {
		Name        string `json:"name"`
		Released    bool   `json:"released"`
		Archived    bool   `json:"archived"`
		ReleaseDate string `json:"releaseDate"`
	}
	// `null` decodes without an error but leaves the slice nil: it is not a
	// list of versions. The decode error is dropped, as in Myself.
	if json.Unmarshal(body, &decoded) != nil || decoded == nil {
		return nil, fmt.Errorf("jira: malformed response from %s", versionsPath)
	}

	versions := make([]Version, len(decoded))
	for i, version := range decoded {
		versions[i] = Version(version)
	}
	return versions, nil
}

// checkStatus maps a response status: 200 is nil, 401 and 403 are
// ErrUnauthorized, anything else names the status and the path.
func checkStatus(status int, path string) error {
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	default:
		return unexpectedStatus(status, path)
	}
}

// getBare is getQuery with the transport error reduced to its cause. The
// http.Client reports a failed request as a *url.Error, whose text quotes
// the whole URL: here that would be the query string, with the JQL. Only
// the cause is kept, so the error names the path and nothing else of the
// request (errors.Is still finds context.Canceled and the like).
func (c *Client) getBare(ctx context.Context, path, rawQuery string) (int, []byte, error) {
	status, body, err := c.getQuery(ctx, path, rawQuery)

	var transport *url.Error
	if errors.As(err, &transport) {
		return 0, nil, fmt.Errorf("jira: requesting %s: %w", path, transport.Err)
	}
	return status, body, err
}

// NextRelease is the next release PickNextRelease chose.
type NextRelease struct {
	Name string
	Date time.Time // zero when unknown
}

// nameDatePattern finds YYYY-MM-DD shaped text in a version name.
var nameDatePattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

// PickNextRelease chooses the next release among versions; ok is false when
// there is no candidate.
//
// Candidates are the versions that are not released, not archived, and
// whose name matches the glob pattern (path.Match; an invalid glob matches
// nothing). A candidate's date is its ReleaseDate when that is a valid
// YYYY-MM-DD, otherwise the first YYYY-MM-DD in its name that is a real
// date, otherwise unknown. The choice is the candidate with the earliest
// date that is today or later (calendar dates in today's location; the time
// of day is ignored; the first in input order on a tie). When no candidate
// has such a date, it is the first candidate WITHOUT a date, in input
// order, with a zero Date. A candidate dated in the past is never chosen.
func PickNextRelease(versions []Version, pattern string, today time.Time) (next NextRelease, ok bool) {
	location := today.Location()
	year, month, dayOfMonth := today.Date()
	todayDate := time.Date(year, month, dayOfMonth, 0, 0, 0, 0, location)

	var dated, dateless NextRelease
	var hasDated, hasDateless bool

	for _, version := range versions {
		if version.Released || version.Archived {
			continue
		}
		if matched, err := path.Match(pattern, version.Name); err != nil || !matched {
			continue
		}

		date, known := versionDate(version, location)
		switch {
		case !known:
			if !hasDateless {
				dateless, hasDateless = NextRelease{Name: version.Name}, true
			}
		case date.Before(todayDate):
			// Past: never the next release.
		case !hasDated || date.Before(dated.Date):
			dated, hasDated = NextRelease{Name: version.Name, Date: date}, true
		}
	}

	if hasDated {
		return dated, true
	}
	return dateless, hasDateless
}

// versionDate returns the calendar date of version as midnight in location.
func versionDate(version Version, location *time.Location) (time.Time, bool) {
	if date, err := time.ParseInLocation(dateLayout, version.ReleaseDate, location); err == nil {
		return date, true
	}
	for _, candidate := range nameDatePattern.FindAllString(version.Name, -1) {
		if date, err := time.ParseInLocation(dateLayout, candidate, location); err == nil {
			return date, true
		}
	}
	return time.Time{}, false
}
