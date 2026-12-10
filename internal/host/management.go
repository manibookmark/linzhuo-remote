package host

import (
	"encoding/hex"

	"lanremote/internal/discovery"
	"lanremote/internal/pairing"
)

// RememberOwnerInvite keeps a manually supplied pairing link for diagnostics
// and signed updates during this desktop process. Discovery grants are never
// registered here by the UI. The peer verifies the owner token on every use.
func (d *Desktop) RememberOwnerInvite(raw string) (int, error) {
	invite, err := pairing.Parse(raw)
	if err != nil {
		return 0, err
	}
	if invite.Address.IsValid() {
		d.rememberOverlayPeer(invite.Address.Addr())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ownerInvites == nil {
		d.ownerInvites = make(map[[32]byte]pairing.Invite)
	}
	d.ownerInvites[invite.Fingerprint] = invite
	return len(d.ownerInvites), nil
}

type managementPeer struct {
	discovery.Device
	invite pairing.Invite
}

func (d *Desktop) managementPeers() []managementPeer {
	discovered := d.discoveredDevices()
	d.mu.Lock()
	defer d.mu.Unlock()
	peers := make([]managementPeer, 0, len(d.ownerInvites))
	for _, invite := range d.ownerInvites {
		id := hex.EncodeToString(invite.Fingerprint[:])
		address := invite.Authority()
		dev := discovery.Device{ID: id, Fingerprint: id, Name: address, Address: address}
		for _, nearby := range discovered {
			if nearby.Address == dev.Address && nearby.Fingerprint == id {
				dev = nearby
				break
			}
		}
		peers = append(peers, managementPeer{Device: dev, invite: invite})
	}
	return peers
}
