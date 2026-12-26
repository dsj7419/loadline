package foreground

import "github.com/dsj7419/loadline/internal/batchfile"

// ErrUnsafeBatch is what errors.Is finds in every BatchError.
var ErrUnsafeBatch = batchfile.ErrUnsafe
