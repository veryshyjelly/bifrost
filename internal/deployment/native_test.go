package deployment

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

func TestNativePreflightCompose(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("Docker Compose required")
	}
	cmd := exec.Command("docker", "compose", "--env-file", "/dev/null", "-f", "compose.native.yaml", "--profile", "*", "config", "--format", "json")
	cmd.Dir = "../.."
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	for _, k := range []string{"DEVICE_PASSWORD", "BRIDGE_PASSWORD", "ADMIN_PASSWORD", "ACCOUNT_ID", "ENCRYPTION_KEY", "ADMIN_TOKEN"} {
		cmd.Env = append(cmd.Env, "NATIVE_"+k+"=fixture")
	}
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var stack struct {
		Name     string
		Networks map[string]struct{ Internal bool }
		Services map[string]struct {
			Environment    map[string]string
			Command, Ports []string
		}
	}
	if err = json.Unmarshal(raw, &stack); err != nil {
		t.Fatal(err)
	}
	if stack.Name != "bifrost-native-lab" || !stack.Networks["default"].Internal || len(stack.Services) != 4 {
		t.Fatal("not isolated")
	}
	for name, n := range map[string]int{"device": 1, "diagnostic": 5, "migrate": 1, "postgres": 3} {
		s, ok := stack.Services[name]
		if !ok || len(s.Ports) != 0 || len(s.Environment) != n {
			t.Fatal(name)
		}
		if (s.Environment["BIFROST_DEVICE_DATABASE_URL"] != "") != (name == "device") {
			t.Fatal("device credential scope")
		}
	}
	s := stack.Services["diagnostic"]
	if len(s.Command) != 1 || s.Command[0] != "serve" || s.Environment["BRIDGE_INGRESS_ENABLED"] != "false" {
		t.Fatal("active runtime")
	}
}
