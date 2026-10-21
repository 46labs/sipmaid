//go:build integration

package endpoint

// setCurrentCall makes c the call the runner drives. Tests reuse an
// endpoint across scenarios with it.
func (d *Diago) setCurrentCall(c *call) {
	d.callsMu.Lock()
	defer d.callsMu.Unlock()
	d.currentCall = c
	d.Session = &Session{d: d, c: c}
}
