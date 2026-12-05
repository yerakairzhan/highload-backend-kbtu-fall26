package interceptor

import (
	"context"
	"sync/atomic"

	"connectrpc.com/connect"
)

// Shed counts the requests LimitInterceptor refused.
var Shed atomic.Int64

// LimitInterceptor serves at most max requests at once and refuses the rest
// immediately with RESOURCE_EXHAUSTED. Under overload a pod keeps answering
// the requests it has capacity for at normal speed instead of answering all
// of them late; clients do not retry this code, so refusals do not come back
// as more load.
func LimitInterceptor(max int) connect.Interceptor {
	slots := make(chan struct{}, max)
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
				return next(ctx, req)
			default:
				Shed.Add(1)
				return nil, connect.NewError(connect.CodeResourceExhausted, nil)
			}
		}
	})
}
