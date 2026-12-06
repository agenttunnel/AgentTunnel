package contracts

// ThreadMode is what a thread is for. It is derived from the thread's runtimes
// (see domain.ThreadState.Mode), named here so the daemon, the wire and the
// desktop client all say the same word.
type ThreadMode string

const (
	ModeDesign    ThreadMode = "design"
	ModePlan      ThreadMode = "plan"
	ModeImplement ThreadMode = "implement"
	ModeReview    ThreadMode = "review"
)
