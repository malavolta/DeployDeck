package release

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	// "Merge pull request #<N> from <owner>/<branch>": the branch is the
	// text after the first "/", so it may itself contain slashes.
	pullRequestSubject = regexp.MustCompile(`^Merge pull request #([0-9]+) from [^/\s]+/(\S+)$`)
	// "Merge branch '<branch>' [of <url>] [into <x>]". Git omits "into <x>"
	// when the target is the repository's default branch.
	branchSubject = regexp.MustCompile(`^Merge branch '([^']+)'(?: of \S+)?(?: into \S+)?$`)
	// "Merge remote-tracking branch 'origin/<branch>'…".
	remoteTrackingSubject = regexp.MustCompile(`^Merge remote-tracking branch 'origin/([^']+)'`)
)

// ParseMergeSubject reads the source branch, and the PR number when there
// is one, out of a merge-commit subject. ok is false for any subject that
// is not one of the recognized merge forms.
func ParseMergeSubject(subject string) (branch string, pr int, ok bool) {
	subject = strings.TrimSpace(subject)

	if match := pullRequestSubject.FindStringSubmatch(subject); match != nil {
		number, err := strconv.Atoi(match[1])
		if err != nil {
			return "", 0, false
		}
		return match[2], number, true
	}
	if match := branchSubject.FindStringSubmatch(subject); match != nil {
		return match[1], 0, true
	}
	if match := remoteTrackingSubject.FindStringSubmatch(subject); match != nil {
		return match[1], 0, true
	}
	return "", 0, false
}
