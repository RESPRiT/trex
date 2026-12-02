package hosts

import "strings"

// SplitTarget reads SESSION@HOST, a session on another server: HOST is a
// host's label or an address, SESSION what trex attach takes there (empty
// for the first session). It splits at the last @ before HOST, so that a
// session's label may hold an @, as an address can only in
// ssh://USER@HOST. ok is false if s has no @.
//
// Whether s is meant that way is the caller's to decide: a session
// labelled s exactly is s, and not SESSION@HOST.
//
// TODO: the @ may read badly (an email-like label); SplitTarget and
// JoinTarget are the only places that know the syntax.
func SplitTarget(s string) (session, host string, ok bool) {
	head := s
	if i := strings.Index(s, "://"); i >= 0 {
		head = s[:i]
	}
	i := strings.LastIndex(head, "@")
	if i < 0 || i == len(s)-1 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// JoinTarget is session on host, as SplitTarget reads it.
func JoinTarget(session, host string) string { return session + "@" + host }
