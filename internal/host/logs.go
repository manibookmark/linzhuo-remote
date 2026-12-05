package host

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/signaling"
	"lanremote/internal/update"
)

func (h *host) logs(w http.ResponseWriter, r *http.Request) {
	if _, ok := localRequester(w, r); !ok {
		return
	}
	mode := diag.NormalizeMode(r.URL.Query().Get("mode"))
	linesLimit := diag.DefaultLines
	if raw := r.URL.Query().Get("lines"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			linesLimit = diag.NormalizeLimit(n)
		}
	}
	report := h.nodeReport(mode, linesLimit)
	signaling.JSON(w, http.StatusOK, report)
}

func (h *host) nodeReport(mode string, linesLimit int) diag.NodeReport {
	mode = diag.NormalizeMode(mode)
	linesLimit = diag.NormalizeLimit(linesLimit)

	h.mu.Lock()
	state := "waiting"
	activePeer := ""
	if h.active != nil {
		state = "connected"
		if h.active.source.IsValid() {
			activePeer = h.active.source.String()
		}
	}
	h.mu.Unlock()

	name := h.currentDeviceName()
	micDevice, micProblem := capture.MicStatus()
	displayInfo := capture.DesktopDiagnostics().Format()
	_, vddDetail := capture.VDDStatus()
	var peers []diag.PeerInfo
	if h.options.peers != nil {
		peers = h.options.peers()
	}
	lines, total := diag.ReadLines(mode, linesLimit)
	return diag.NodeReport{
		Device:      name,
		Version:     update.BuildVersion,
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		PID:         os.Getpid(),
		Address:     h.invite.Address.String(),
		Link:        string(h.link),
		State:       state,
		ActivePeer:  activePeer,
		Display:     displayInfo,
		VDD:         vddDetail,
		ServiceMode: capture.IsRunningAsSystem(),
		MicDevice:   micDevice,
		MicProblem:  micProblem,
		UptimeSec:  diag.UptimeSeconds(),
		Now:        time.Now().Format(time.RFC3339),
		LogPath:    diag.LogFile(),
		Mode:       mode,
		TotalLines: total,
		Peers:      peers,
		Lines:      lines,
	}
}

func discoveryPeers(search *discovery.Service) []diag.PeerInfo {
	if search == nil {
		return nil
	}
	devs := search.Devices()
	if len(devs) == 0 {
		return nil
	}
	out := make([]diag.PeerInfo, 0, len(devs))
	for _, dev := range devs {
		out = append(out, diag.PeerInfo{
			ID:          dev.ID,
			Name:        dev.Name,
			Address:     dev.Address,
			Fingerprint: dev.Fingerprint,
			MAC:         dev.MAC,
		})
	}
	return out
}

func (d *Desktop) syncPeersSnapshot(ctx context.Context, self diag.PeerInfo, search *discovery.Service) {
	path := diag.PeersSnapshotPath()
	d.mu.Lock()
	svcMode := d.serviceMode
	d.mu.Unlock()
	svcPeersPath := ""
	svcStatusPath := ""
	if svcMode {
		svcPeersPath = diag.ServicePeersSnapshotPath()
		svcStatusPath = diag.ServiceStatusPath()
		if svcPeersPath != "" {
			path = svcPeersPath
		}
	}
	if path == "" {
		return
	}
	pid := os.Getpid()
	defer diag.RemovePeersSnapshotIfOwner(path, pid)
	if svcStatusPath != "" {
		defer func() { _ = os.Remove(svcStatusPath) }()
	}

	lastKey := ""
	var lastWrite time.Time
	writeIfNeeded := func(force bool) {
		devs := search.Devices()
		peers := discoveryPeers(search)
		curName := d.DeviceName()
		self.Name = curName
		if svcStatusPath != "" {
			d.mu.Lock()
			st := d.status
			d.mu.Unlock()
			writeServiceStatusSnapshot(svcStatusPath, ServiceStatusSnapshot{
				OwnerPID:  pid,
				Version:   update.BuildVersion,
				UpdatedAt: time.Now(),
				State:     st.State,
				Address:   st.Address,
				Invite:    st.Invite,
				Name:      curName,
				Devices:   devs,
			})
		}
		keyBytes, _ := json.Marshal(struct {
			Name  string          `json:"name"`
			Peers []diag.PeerInfo `json:"peers"`
		}{Name: curName, Peers: peers})
		key := string(keyBytes)
		if !force && key == lastKey && time.Since(lastWrite) < 30*time.Second {
			return
		}
		snap := diag.PeersSnapshot{
			OwnerPID:  pid,
			UpdatedAt: time.Now(),
			Version:   update.BuildVersion,
			Self:      self,
			Peers:     peers,
		}
		if err := diag.WritePeersSnapshot(path, snap); err == nil {
			lastKey = key
			lastWrite = time.Now()
		}
	}

	writeIfNeeded(true)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			writeIfNeeded(false)
		}
	}
}

// CollectLogs collects diagnostic logs from this device and/or discovered LAN
// peers over fingerprint-pinned TLS. target may be "all" (default), "local",
// or a specific peer ID / name / IP.
func (d *Desktop) CollectLogs(ctx context.Context, target, mode string, linesLimit int) []diag.NodeReport {
	mode = diag.NormalizeMode(mode)
	linesLimit = diag.NormalizeLimit(linesLimit)
	target = strings.TrimSpace(target)
	if target == "" {
		target = "all"
	}

	d.mu.Lock()
	var listener *host
	var search *discovery.Service
	status := d.status
	if d.run != nil && d.run.ctx.Err() == nil {
		listener, search = d.run.host, d.run.search
	}
	d.mu.Unlock()

	var localReport diag.NodeReport
	if listener != nil {
		localReport = listener.nodeReport(mode, linesLimit)
	} else {
		lines, total := diag.ReadLines(mode, linesLimit)
		micDevice, micProblem := capture.MicStatus()
		localReport = diag.NodeReport{
			Device:     d.DeviceName(),
			Version:    update.BuildVersion,
			OS:         runtime.GOOS,
			Arch:       runtime.GOARCH,
			PID:        os.Getpid(),
			Address:    status.Address,
			State:      status.State,
			Display:    capture.DesktopDiagnostics().Format(),
			MicDevice:  micDevice,
			MicProblem: micProblem,
			UptimeSec:  diag.UptimeSeconds(),
			Now:        time.Now().Format(time.RFC3339),
			LogPath:    diag.LogFile(),
			Mode:       mode,
			TotalLines: total,
			Lines:      lines,
		}
	}
	localReport.Local = true

	if strings.EqualFold(target, "local") || strings.EqualFold(target, "self") {
		return []diag.NodeReport{localReport}
	}

	peers := discoveryPeers(search)
	if len(peers) == 0 {
		for _, dev := range d.discoveredDevices() {
			peers = append(peers, diag.PeerInfo{
				ID:          dev.ID,
				Name:        dev.Name,
				Address:     dev.Address,
				Fingerprint: dev.Fingerprint,
				MAC:         dev.MAC,
			})
		}
	}
	var selected []diag.PeerInfo
	if strings.EqualFold(target, "all") {
		selected = peers
	} else {
		needle := strings.ToLower(target)
		for _, p := range peers {
			if strings.EqualFold(p.ID, target) ||
				strings.Contains(strings.ToLower(p.Name), needle) ||
				strings.Contains(strings.ToLower(p.Address), needle) {
				selected = append(selected, p)
			}
		}
	}

	remoteReports := make([]diag.NodeReport, len(selected))
	seenAddr := map[string]bool{localReport.Address: true}
	var wg sync.WaitGroup
	for i, peer := range selected {
		seenAddr[peer.Address] = true
		wg.Add(1)
		go func(idx int, p diag.PeerInfo) {
			defer wg.Done()
			inv, err := diag.PeerInvite(p.Address, p.Fingerprint)
			if err != nil {
				remoteReports[idx] = diag.NodeReport{
					Device:  p.Name,
					Address: p.Address,
					Mode:    mode,
					Now:     time.Now().Format(time.RFC3339),
					Error:   err.Error(),
				}
				return
			}
			rep, err := diag.FetchPeerLogs(ctx, inv, mode, linesLimit)
			if err != nil {
				remoteReports[idx] = diag.NodeReport{
					Device:  p.Name,
					Address: p.Address,
					Mode:    mode,
					Now:     time.Now().Format(time.RFC3339),
					Error:   err.Error(),
				}
				return
			}
			remoteReports[idx] = rep
		}(i, peer)
	}
	wg.Wait()

	// Transitive 1-hop discovery: if any reachable peer knows another LAN device
	// that this host did not directly hear over UDP broadcast, fetch its logs too.
	if strings.EqualFold(target, "all") {
		var extra []diag.PeerInfo
		for _, rep := range remoteReports {
			for _, p := range rep.Peers {
				if p.Address == "" || p.Fingerprint == "" || seenAddr[p.Address] {
					continue
				}
				seenAddr[p.Address] = true
				extra = append(extra, p)
			}
		}
		if len(extra) > 0 {
			extraReports := make([]diag.NodeReport, len(extra))
			var wg2 sync.WaitGroup
			for i, peer := range extra {
				wg2.Add(1)
				go func(idx int, p diag.PeerInfo) {
					defer wg2.Done()
					inv, err := diag.PeerInvite(p.Address, p.Fingerprint)
					if err != nil {
						return
					}
					rep, err := diag.FetchPeerLogs(ctx, inv, mode, linesLimit)
					if err != nil {
						extraReports[idx] = diag.NodeReport{
							Device:  p.Name,
							Address: p.Address,
							Mode:    mode,
							Now:     time.Now().Format(time.RFC3339),
							Error:   err.Error(),
						}
						return
					}
					extraReports[idx] = rep
				}(i, peer)
			}
			wg2.Wait()
			for _, rep := range extraReports {
				if rep.Device != "" || rep.Address != "" {
					remoteReports = append(remoteReports, rep)
				}
			}
		}
	}

	sort.Slice(remoteReports, func(i, j int) bool {
		if remoteReports[i].Device == remoteReports[j].Device {
			return remoteReports[i].Address < remoteReports[j].Address
		}
		return remoteReports[i].Device < remoteReports[j].Device
	})

	if strings.EqualFold(target, "all") {
		return append([]diag.NodeReport{localReport}, remoteReports...)
	}
	if len(remoteReports) == 0 && (strings.Contains(strings.ToLower(localReport.Device), strings.ToLower(target)) ||
		strings.Contains(strings.ToLower(localReport.Address), strings.ToLower(target))) {
		return []diag.NodeReport{localReport}
	}
	return remoteReports
}

func selfPeerInfo(name string, inviteAddress string, fingerprint [32]byte) diag.PeerInfo {
	fp := hex.EncodeToString(fingerprint[:])
	return diag.PeerInfo{
		ID:          fp,
		Name:        name,
		Address:     inviteAddress,
		Fingerprint: fp,
	}
}
