package fcvm

// SandboxVMEnded returns a channel that closes when the VM process of a
// session exits without its owner asking. It is already closed when the
// instance is not live or its process has exited, and never closes for a VM
// that is destroyed or paused.
func (m *Manager) SandboxVMEnded(instance string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.live[instance]
	if inst == nil {
		ended := make(chan struct{})
		close(ended)
		return ended
	}
	if inst.vmEnded == nil {
		inst.vmEnded = make(chan struct{})
		if inst.exited {
			close(inst.vmEnded)
		}
	}
	return inst.vmEnded
}

// sandboxExited tells a session VM's owner that its process exited, and
// reports whether inst is one. The owner is vmmd's RunSandbox: it ends the
// session's stream and destroys the VM. schedd keeps no instance row for a
// session, so a liveness report would be refused and retried for ever.
func (m *Manager) sandboxExited(inst *Instance, instance string, exitCode int) bool {
	if inst.SandboxID == "" {
		return false
	}
	m.mu.Lock()
	first := !inst.exited
	inst.exited = true
	if first && inst.vmEnded != nil {
		close(inst.vmEnded)
	}
	m.mu.Unlock()
	if first {
		m.log.Warn("sandbox VM process exited", "instance", instance, "sandbox_id", inst.SandboxID, "exit_code", exitCode)
	}
	return true
}
