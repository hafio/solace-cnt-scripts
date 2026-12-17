package engine

import "errors"

// ErrDeclined is the one error value a declined question travels on. An operation in which the
// operator answered no returns it (wrapped or bare); the command layer prints it as an info line
// on stderr, writes no closing line and exits 0, because nothing was changed.
var ErrDeclined = errors.New("cancelled; nothing was changed")
