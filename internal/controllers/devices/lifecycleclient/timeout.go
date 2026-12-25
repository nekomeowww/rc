package lifecycleclient

import (
	"context"
	"time"

	"google.golang.org/grpc"
)

func invokeTimeout(timeout time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		return invoke(ctx, method, req, reply, cc, opts...)
	}
}
