//go:build !linux

package node

import "context"

func nativeUpdateOperatorManaged() bool { return false }

// macOS launchd and other native managers retain their own lifecycle.
func startNativeLifecycleReconcile(context.Context, bool) func() { return func() {} }
