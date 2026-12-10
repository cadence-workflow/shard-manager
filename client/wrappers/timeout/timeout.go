package timeout

import (
	"context"
	"time"
)

const (
	// ShardDistributorDefaultTimeout is the default timeout used to make calls
	ShardDistributorDefaultTimeout = time.Second * 10
	// ShardDistributorExecutorDefaultTimeout is the default timeout used to make calls
	ShardDistributorExecutorDefaultTimeout = time.Second * 10
)

func createContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if timeout > 0 {
		return context.WithTimeout(parent, timeout)
	}
	return context.WithCancel(parent)
}
