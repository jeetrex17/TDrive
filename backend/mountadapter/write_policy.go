package mountadapter

import (
	"sync"

	"TDrive/backend/mountfs"
)

// Some editors first move or delete an encrypted original and then save under
// its old name. Remember the name before the engine can publish that vacancy,
// even when the mutation later reports an uncertain outcome. A folder rename
// must not lose the protection, so use its stable ID and the namespace key.
type protectedName struct {
	parentID string
	key      string
}

// Keep history for the mount lifetime. At capacity, treat every name as
// protected until remount rather than losing an earlier protection.
const maxProtectedNames = 4096

type protectedNames struct {
	mu    sync.Mutex
	names map[protectedName]struct{}
}

func (p *protectedNames) remember(file Node) {
	if file.Kind != mountfs.KindFile || !file.Encrypted {
		return
	}
	name := protectedName{file.ParentID, mountfs.NameKey(file.Name)}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.names == nil {
		p.names = make(map[protectedName]struct{})
	}
	if len(p.names) < maxProtectedNames {
		p.names[name] = struct{}{}
	}
}

func (p *protectedNames) contains(parentID, name string) bool {
	key := protectedName{parentID, mountfs.NameKey(name)}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, guarded := p.names[key]
	return guarded || len(p.names) >= maxProtectedNames
}
