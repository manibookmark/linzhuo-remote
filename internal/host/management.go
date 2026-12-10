package host

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"

	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/pairing"
)

const maxStoredOwnerInvites = 24

// RememberOwnerInvite keeps a manually supplied pairing link for diagnostics
// and signed updates (persisted in user preferences when configured). Discovery
// grants are never registered here by the UI.
func (d *Desktop) RememberOwnerInvite(raw string) (int, error) {
	invite, err := pairing.Parse(raw)
	if err != nil {
		return 0, err
	}
	if invite.Address.IsValid() {
		d.rememberOverlayPeer(invite.Address.Addr())
	}
	d.mu.Lock()
	if d.ownerInvites == nil {
		d.ownerInvites = make(map[[32]byte]pairing.Invite)
	}
	d.ownerInvites[invite.Fingerprint] = invite
	count := len(d.ownerInvites)
	path := d.ownerInvitesPath
	var snapshot []string
	if path != "" {
		snapshot = make([]string, 0, len(d.ownerInvites))
		for _, inv := range d.ownerInvites {
			snapshot = append(snapshot, inv.String())
		}
		sort.Strings(snapshot)
		if len(snapshot) > maxStoredOwnerInvites {
			snapshot = snapshot[:maxStoredOwnerInvites]
		}
	}
	d.mu.Unlock()
	if path != "" {
		saveOwnerInvites(path, snapshot)
	}
	return count, nil
}

func loadOwnerInvites(path string) map[[32]byte]pairing.Invite {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var raw []string
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil
	}
	invites := make(map[[32]byte]pairing.Invite, len(raw))
	for _, item := range raw {
		inv, err := pairing.Parse(item)
		if err != nil {
			continue
		}
		invites[inv.Fingerprint] = inv
		if len(invites) >= maxStoredOwnerInvites {
			break
		}
	}
	if len(invites) == 0 {
		return nil
	}
	return invites
}

func saveOwnerInvites(path string, invites []string) {
	data, err := json.Marshal(invites)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

type managementPeer struct {
	discovery.Device
	invite pairing.Invite
}

// managementPeers returns only hosts explicitly paired via owner pairing links
// (used by diagnostic log collection, which always requires owner capability).
func (d *Desktop) managementPeers() []managementPeer {
	discovered := d.discoveredDevices()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.managementPeersLocked(discovered)
}

func (d *Desktop) managementPeersLocked(discovered []discovery.Device) []managementPeer {
	peers := make([]managementPeer, 0, len(d.ownerInvites))
	for _, invite := range d.ownerInvites {
		id := hex.EncodeToString(invite.Fingerprint[:])
		address := invite.Authority()
		dev := discovery.Device{ID: id, Fingerprint: id, Name: address, Address: address}
		for _, nearby := range discovered {
			fp := nearby.Fingerprint
			if fp == "" {
				fp = nearby.ID
			}
			if fp == id {
				dev = nearby
				if dev.Fingerprint == "" {
					dev.Fingerprint = id
				}
				if dev.Address == "" {
					dev.Address = address
				}
				break
			}
		}
		peers = append(peers, managementPeer{Device: dev, invite: invite})
	}
	return peers
}

// syncUpdatePeers returns the deduplicated set of peers eligible for bulk
// signed update synchronization: all owner-paired hosts (keeping their owner
// Bearer token) plus all currently discovered LAN/overlay peers.
func (d *Desktop) syncUpdatePeers() []managementPeer {
	discovered := d.discoveredDevices()
	d.mu.Lock()
	peers := d.managementPeersLocked(discovered)
	d.mu.Unlock()

	seen := make(map[string]struct{}, len(peers)+len(discovered))
	for _, p := range peers {
		if p.ID != "" {
			seen[p.ID] = struct{}{}
		}
	}
	for _, dev := range discovered {
		fp := dev.Fingerprint
		if fp == "" {
			fp = dev.ID
		}
		if fp == "" {
			continue
		}
		if _, exists := seen[fp]; exists {
			continue
		}
		inv, err := diag.PeerInvite(dev.Address, fp)
		if err != nil {
			continue
		}
		if dev.ID == "" {
			dev.ID = fp
		}
		if dev.Fingerprint == "" {
			dev.Fingerprint = fp
		}
		seen[fp] = struct{}{}
		peers = append(peers, managementPeer{Device: dev, invite: inv})
	}
	return peers
}

func (d *Desktop) countSyncUpdatePeers(discovered []discovery.Device) int {
	d.mu.Lock()
	seen := make(map[string]struct{}, len(d.ownerInvites)+len(discovered))
	for fp := range d.ownerInvites {
		seen[hex.EncodeToString(fp[:])] = struct{}{}
	}
	d.mu.Unlock()

	for _, dev := range discovered {
		fp := dev.Fingerprint
		if fp == "" {
			fp = dev.ID
		}
		if fp == "" {
			continue
		}
		if _, exists := seen[fp]; exists {
			continue
		}
		if _, err := diag.PeerInvite(dev.Address, fp); err != nil {
			continue
		}
		seen[fp] = struct{}{}
	}
	return len(seen)
}
