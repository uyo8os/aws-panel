package http

import (
	"net/url"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/web"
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

func TestScheduleProtectionFormDefaultsAndReadsThresholdPerScope(t *testing.T) {
	renderer, err := web.NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	target := contract.RefreshTarget{Kind: contract.LightsailTraffic}
	defaults, err := renderer.Render("inventory-traffic-protection", target)
	if err != nil || !strings.Contains(string(defaults), `data-traffic-stop-off >`) || !strings.Contains(string(defaults), `value="90" disabled`) {
		t.Fatalf("new rule must default to off: %s, %v", defaults, err)
	}
	target.StopAtPercent = 83
	configured, err := renderer.Render("inventory-traffic-protection", target)
	if err != nil || !strings.Contains(string(configured), `data-traffic-stop-toggle checked`) || !strings.Contains(string(configured), `value="83" required`) {
		t.Fatalf("saved rule must preserve its percentage: %s, %v", configured, err)
	}
	data := url.Values{
		"connection_id": {"first", "second"}, "kind": {contract.LightsailTraffic, contract.EC2Traffic},
		"region": {"ap-northeast-1", "us-east-1"}, "stop_at_percent": {"90", "0"},
	}
	c := app.NewContext(0)
	c.Request.Header.SetMethod("POST")
	c.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.Request.SetBodyString(data.Encode())
	targets, err := targetsFromForm(c)
	if err != nil || len(targets) != 2 || targets[0].StopAtPercent != 90 || targets[1].StopAtPercent != 0 || targets[0].Region != "ap-northeast-1" {
		t.Fatalf("incorrect form scope thresholds: %+v, %v", targets, err)
	}
}
