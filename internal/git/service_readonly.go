package git

import "context"

// BranchHead returns the commit branch points at: the local branch's, or
// origin's remote-tracking one when there is no local branch. ok is false
// when neither exists. It reads refs only and never fetches. The full ref
// names keep a tag or another ref of the same short name from answering for
// the branch.
func (s *Service) BranchHead(ctx context.Context, dir, branch string) (sha string, ok bool, err error) {
	if sha, ok, err = s.revParseVerify(ctx, dir, "refs/heads/"+branch); err != nil || ok {
		return sha, ok, err
	}
	return s.revParseVerify(ctx, dir, "refs/remotes/origin/"+branch)
}
