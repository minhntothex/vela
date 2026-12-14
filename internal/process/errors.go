package process

import "errors"

// ErrCleanup means callers must retain workspace ownership until cleanup is verified.
var ErrCleanup = errors.New("process cleanup incomplete")
