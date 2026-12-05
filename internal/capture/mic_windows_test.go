package capture

import "testing"

func TestMatchVirtualMicPairSupportsDefaultAndRenamedVBCable(t *testing.T) {
	renders := []wasapiEndpointDesc{
		{id: "{r0}", name: "扬声器 (Realtek(R) Audio)"},
		{id: "{r1}", name: "CABLE In 16ch (VB-Audio Virtual Cable)"},
		{id: "{r2}", name: "CABLE Input (VB-Audio Virtual Cable)"},
	}
	captures := []wasapiEndpointDesc{
		{id: "{c0}", name: "麦克风阵列 (Realtek(R) Audio)"},
		{id: "{c1}", name: "XLive Studio (VB-Audio Virtual Cable)"},
	}
	info, ok := matchVirtualMicPair(renders, captures)
	if !ok {
		t.Fatal("expected VB-Audio Virtual Cable pair to match")
	}
	if info.RenderID != "{r2}" || info.CaptureID != "{c1}" {
		t.Fatalf("unexpected pair: %+v", info)
	}
}

func TestMatchVirtualMicPairNoVirtualCable(t *testing.T) {
	renders := []wasapiEndpointDesc{{id: "{r0}", name: "扬声器 (Realtek(R) Audio)"}}
	captures := []wasapiEndpointDesc{{id: "{c0}", name: "麦克风阵列 (Realtek(R) Audio)"}}
	if _, ok := matchVirtualMicPair(renders, captures); ok {
		t.Fatal("physical audio devices should not be matched as a virtual mic cable")
	}
}

func TestFindVirtualMicProbe(t *testing.T) {
	info, ok := FindVirtualMic()
	t.Logf("FindVirtualMic: ok=%v info=%+v", ok, info)
	name, problem := MicStatus()
	t.Logf("MicStatus: name=%q problem=%q", name, problem)
}
