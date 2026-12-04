package vm

import (
	"strings"
	"testing"
)

// TestRenderDomainXML_BalloonReportsFreePages proves every rendered virtio balloon reports
// free pages, so a guest returns the memory it frees to the host:
// the implicit default, a declared virtio balloon, and one from xml_passthrough — while a
// balloon of another model is rendered exactly as declared.
func TestRenderDomainXML_BalloonReportsFreePages(t *testing.T) {
	cases := []struct {
		name string
		lv   *LibvirtDomain
		want string
		deny string
	}{
		{name: "no balloon declared", lv: nil,
			want: `<memballoon model="virtio" freePageReporting="on">`},
		{name: "declared virtio balloon",
			lv:   &LibvirtDomain{Devices: &LibvirtDevices{MemBalloon: &LibvirtMemBalloon{Model: "virtio", Autodeflate: "on"}}},
			want: `<memballoon model="virtio" autodeflate="on" freePageReporting="on">`},
		{name: "xml_passthrough balloon",
			lv:   &LibvirtDomain{XMLPassthrough: `<devices><memballoon model='virtio'/></devices>`},
			want: `<memballoon model="virtio" freePageReporting="on">`},
		{name: "balloon model none stays off",
			lv:   &LibvirtDomain{Devices: &LibvirtDevices{MemBalloon: &LibvirtMemBalloon{Model: "none"}}},
			want: `<memballoon model="none">`, deny: `freePageReporting`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			xmlOut, err := RenderDomainXML(gpuSpec(tc.lv), gpuRt)
			if err != nil {
				t.Fatalf("RenderDomainXML: %v", err)
			}
			if !strings.Contains(xmlOut, tc.want) {
				t.Errorf("want %s\n---\n%s", tc.want, xmlOut)
			}
			if tc.deny != "" && strings.Contains(xmlOut, tc.deny) {
				t.Errorf("must not contain %s\n---\n%s", tc.deny, xmlOut)
			}
			if n := strings.Count(xmlOut, "<memballoon"); n != 1 {
				t.Errorf("want exactly one <memballoon>, got %d\n---\n%s", n, xmlOut)
			}
		})
	}
}
