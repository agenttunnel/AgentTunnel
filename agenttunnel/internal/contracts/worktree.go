package contracts

// WorktreeRef is the git worktree a thread's agents work in: a checkout of a
// fresh branch, kept beside the project rather than inside it. The thread
// carries the ref, so every workdir resolver can find it from the event log.
type WorktreeRef struct {
	// Path is the worktree directory; Branch is the branch checked out there and
	// Base is the branch it was cut from.
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	// Inherited marks a borrowed view of another thread's worktree (a pipeline
	// review's build, or an older subthread's parent). It shares the
	// directory but never owns it, so it is never removed with the borrower.
	Inherited bool `json:"inherited,omitempty"`
}

// Checkout is an extra checkout a thread works in beside its own worktree. A
// multi-request review carries one per request after the first, which is the
// thread's own worktree. URL is the request the checkout holds and Title its
// name; the thread owns the worktree and removes it with the thread.
type Checkout struct {
	URL      string      `json:"url"`
	Title    string      `json:"title,omitempty"`
	Worktree WorktreeRef `json:"worktree"`
}
