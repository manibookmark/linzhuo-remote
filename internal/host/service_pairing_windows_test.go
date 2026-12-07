//go:build windows

package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestServicePairingAccess(t *testing.T) {
	base := fmt.Sprintf(`Software\LinzhuoPairingTest-%d`, os.Getpid())
	parent, _, err := registry.CreateKey(registry.CURRENT_USER, base, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		parent.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, base); err != nil {
			t.Error(err)
		}
	}()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// Only this test's HKCU subkey is used. The real SCM service is never opened.
	owner := user.User.Sid.String()
	instance := "00000000000000000000000000000000"
	name := pairingKey + "-" + instance
	key, _, err := pairingSessionKey(parent, owner, instance)
	if err == nil {
		key.Close()
	} else if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
	// The descriptor applies at creation. A non-elevated owner cannot open
	// the newly created key for writing; open it independently as the GUI.
	key, err = registry.OpenKey(parent, name, registry.QUERY_VALUE|windows.READ_CONTROL|windows.WRITE_DAC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		defer key.Close()
		// Restore delete permission for cleanup of this temporary HKCU key.
		sd, err := windows.SecurityDescriptorFromString("D:P(A;;KA;;;" + owner + ")")
		if err != nil {
			t.Error(err)
			return
		}
		acl, _, err := sd.DACL()
		if err != nil {
			t.Error(err)
			return
		}
		if err := windows.SetSecurityInfo(windows.Handle(key), windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
			t.Error(err)
			return
		}
		if err := registry.DeleteKey(parent, name); err != nil {
			t.Error(err)
		}
	}()
	sd, err := windows.GetSecurityInfo(windows.Handle(key), windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	want, err := windows.SecurityDescriptorFromString("D:P(A;;KA;;;SY)(A;;KA;;;BA)(A;;KR;;;" + owner + ")")
	if err != nil {
		t.Fatal(err)
	}
	if sd.String() != want.String() {
		t.Fatalf("unexpected registry permissions: %s", sd.String())
	}
	again, _, err := pairingSessionKey(parent, owner, "00000000000000000000000000000000")
	if err == nil {
		again.Close()
		t.Fatal("reused an existing key")
	}
}

func TestPublicServiceSnapshotOmitsCredential(t *testing.T) {
	snap := ServiceStatusSnapshot{OwnerPID: 354, PairingInstance: "public-session-id", Invite: "test-secret"}
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "invite") || strings.Contains(string(data), "test-secret") {
		t.Fatal("credential in public status")
	}
	var legacy ServiceStatusSnapshot
	if err := json.Unmarshal([]byte(`{"ownerPid":354,"invite":"legacy-secret"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Invite != "" {
		t.Fatal("trusted credential from legacy public file")
	}
}
