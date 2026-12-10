package transfer

import (
	"context"
	"io"
	"time"
)

// WithActivityTimeout cancels a stream after an uninterrupted period with no
// data read. The returned function wraps the reader, and stop releases the timer.
func WithActivityTimeout(parent context.Context) (ctx context.Context, wrap func(io.Reader) io.Reader, stop func()) {
	ctx, cancel := context.WithCancel(parent)
	timer := time.AfterFunc(Timeout, cancel)
	wrap = func(reader io.Reader) io.Reader {
		return activityReader{reader: reader, ctx: ctx, timer: timer}
	}
	stop = func() {
		cancel()
		timer.Stop()
	}
	return ctx, wrap, stop
}

type activityReader struct {
	reader io.Reader
	ctx    context.Context
	timer  *time.Timer
}

func (r activityReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(data)
	if n > 0 && r.ctx.Err() == nil {
		r.timer.Reset(Timeout)
	}
	return n, err
}
