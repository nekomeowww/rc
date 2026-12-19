package workspaces

import (
	"strconv"
	"sync"
	"time"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// hotMountBackoff tracks consecutive exits per hot mount so a helper that exits
// once (for example after a node reboot) remounts immediately, while a helper
// that exits repeatedly without becoming Ready backs off exponentially.
type hotMountBackoff struct {
	admissionRetries

	mu    sync.Mutex
	exits map[string]int
}

func hotMountBackoffKey(workspace *workspacesv1alpha1.Workspace, mount workspaceobj.HotWorktreeMount) string {
	return string(workspace.UID) + "/" + strconv.FormatInt(workspace.Generation, 10) + "/" + mount.Name + "/" + workspaceobj.HotMountSignature(mount)
}

func (b *hotMountBackoff) recordExit(key string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.exits == nil {
		b.exits = map[string]int{}
	}

	b.exits[key]++

	// Remount immediately after a single transient exit; back off once the
	// replacement exits again before becoming Ready.
	if b.exits[key] <= 1 {
		return 0
	}

	return b.record(key)
}

func (b *hotMountBackoff) clear(key string) {
	b.mu.Lock()
	delete(b.exits, key)
	b.admissionRetries.clear(key)
	b.mu.Unlock()
}
