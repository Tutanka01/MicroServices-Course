package storage

import (
	"context"
	"errors"
	"io"
)

// WithErrorHook returns s with onUnavailable called each time one of its
// calls fails with ErrUnavailable (metrics). A missing object, a cancelled
// request or a failing source of Put is not a storage failure and is not
// reported. Errors met while reading an open object are not seen here: the
// HTTP layer logs a transfer broken half-way.
func WithErrorHook(s ObjectStore, onUnavailable func(Op)) ObjectStore {
	if onUnavailable == nil {
		return s
	}
	return &observed{next: s, hook: onUnavailable}
}

type observed struct {
	next ObjectStore
	hook func(Op)
}

func (o *observed) report(op Op, err error) error {
	if errors.Is(err, ErrUnavailable) {
		o.hook(op)
	}
	return err
}

func (o *observed) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	return o.report(OpPut, o.next.Put(ctx, key, r, size, contentType))
}

func (o *observed) Open(ctx context.Context, key string) (io.ReadSeekCloser, ObjectInfo, error) {
	body, info, err := o.next.Open(ctx, key)
	return body, info, o.report(OpOpen, err)
}

func (o *observed) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	info, err := o.next.Stat(ctx, key)
	return info, o.report(OpStat, err)
}

func (o *observed) Remove(ctx context.Context, key string) error {
	return o.report(OpRemove, o.next.Remove(ctx, key))
}

func (o *observed) Ping(ctx context.Context) error {
	return o.report(OpPing, o.next.Ping(ctx))
}
