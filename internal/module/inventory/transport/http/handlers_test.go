package http

import (
	"net/url"
	"testing"

	"github.com/uyo8os/aws-panel/internal/module/inventory/contract"
)

func TestLightsailInstanceActions(t *testing.T) {
	instance := contract.Resource{
		Kind: contract.LightsailInstance, Name: "Debian-1", Region: "ap-northeast-1", Present: true,
		ResourceID: "arn:aws:lightsail:ap-northeast-1:123456789012:Instance/example",
	}
	for _, tc := range []struct {
		state string
		want  []string
	}{
		{"running", []string{"stop", "reboot", "terminate"}},
		{"stopped", []string{"start", "terminate"}},
		{"pending", nil},
	} {
		t.Run(tc.state, func(t *testing.T) {
			instance.State = tc.state
			actions, danger := instanceActions(instance, "connection-id")
			links := append(actions, danger...)
			if len(links) != len(tc.want) || len(danger) != min(1, len(tc.want)) {
				t.Fatalf("unexpected actions for %s: %+v, danger %+v", tc.state, actions, danger)
			}
			for i, link := range links {
				target, err := url.Parse(link.URL)
				if err != nil || !link.Post || target.Path != "/lightsail/instance-plans" {
					t.Fatalf("unexpected preview entry: %+v", link)
				}
				if options := target.Query(); options.Get("action") != tc.want[i] || options.Get("instance_name") != instance.Name || options.Get("instance_arn") != instance.ResourceID {
					t.Fatalf("preview must carry the selected instance: %v", options)
				}
			}
		})
	}
}
