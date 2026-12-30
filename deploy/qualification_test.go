package deploy

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQualificationGateRejectsIncompleteEvidence(t *testing.T) {
	const source, target = "v0.22.0", "v1.0.0"
	root := t.TempDir()
	call := func(args ...string) ([]byte, error) {
		t.Helper()
		return exec.Command("sh", append([]string{"qualification.sh"}, args...)...).CombinedOutput()
	}
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	assets := func(tag string) (string, json.RawMessage) {
		t.Helper()
		dir := t.TempDir()
		names := []string{"install.sh", "upgrade-path", "pantalan_" + tag + "_linux_amd64"}
		if tag == source {
			names = append(names, "pantalan_"+tag+"_linux_arm64")
		}
		for _, name := range names {
			write(dir, name, name+"\n")
		}
		cmd := exec.Command("sha256sum", names...)
		cmd.Dir = dir
		sum, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		write(dir, "SHA256SUMS", string(sum))
		raw, err := call("assets", tag, dir)
		if err != nil {
			t.Fatalf("asset fingerprint: %v: %s", err, raw)
		}
		return dir, raw
	}
	sourceDir, sourceDigest := assets(source)
	targetDir, targetDigest := assets(target)
	arm := "pantalan_" + target + "_linux_arm64"
	write(targetDir, arm, "unexpected arm64 binary")
	if out, err := call("assets", target, targetDir); err == nil || !strings.Contains(string(out), "unexpected "+target+" assets") {
		t.Fatalf("unexpected arm64 asset was not rejected: %v: %s", err, out)
	}
	if err := os.Remove(filepath.Join(targetDir, arm)); err != nil {
		t.Fatal(err)
	}
	scenarios := map[string]string{}
	for _, s := range strings.Fields("reboot populated-upgrade dashboard-upgrade api-upgrade automatic-upgrade unsupported-jump download-failure interrupted-download checksum-failure low-space interrupted-replacement failed-migration dashboard-failure live-capture-retention mixed-agents missing-corrupt-points interrupted-recovery delayed-rollback offline-ssh retry-suspension fenced-clean-node ipv6-firewall") {
		scenarios[s] = "pass"
	}
	rows := map[string]any{"source": source, "target": target, "source_assets": sourceDigest, "target_assets": targetDigest, "substrate": "kvm", "scenarios": scenarios}
	save := func(distro, arch string) {
		t.Helper()
		rows["distro"], rows["arch"] = distro, arch
		raw, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		write(root, distro+"-"+arch+".json", string(raw))
	}
	for _, distro := range []string{"debian-12", "debian-13", "ubuntu-24.04", "ubuntu-26.04"} {
		if distro == "ubuntu-24.04" {
			scenarios["snap-docker"] = "pass"
		}
		save(distro, "amd64")
		delete(scenarios, "snap-docker")
	}
	gate := func(ok bool) {
		t.Helper()
		out, err := call("verify", source, sourceDir, target, targetDir, root)
		if (err == nil) != ok {
			t.Fatalf("want gate pass=%t, got %v: %s", ok, err, out)
		}
	}
	gate(true)
	var events strings.Builder
	const test = "TestVMReleaseQualification/debian-12"
	for scenario := range scenarios {
		fmt.Fprintf(&events, `{"Action":"output","Test":%q,"Output":%q}`+"\n", test+"/populated", "qualification_test.go:99: qualification-pass: "+scenario+"\n")
	}
	fmt.Fprintf(&events, `{"Action":"pass","Test":%q}`+"\n"+`{"Action":"pass"}`+"\n", test)
	trace := filepath.Join(root, "drill.jsonl")
	record := func(arch, suffix string, want bool) []byte {
		t.Helper()
		write(root, "drill.jsonl", events.String()+suffix)
		out, err := call("record", source, sourceDir, target, targetDir, "debian-12", arch, trace)
		if (err == nil) != want {
			t.Fatalf("want recorder pass=%t, got %v: %s", want, err, out)
		}
		return out
	}
	recorded := record("amd64", "", true)
	record("arm64", "", false)
	record("amd64", `{"Action":"skip","Test":"TestVMReleaseQualification/debian-12/ssh-recovery"}`, false)
	record("amd64", `{"Action":"fail","Test":"TestVMReleaseQualification/debian-12/ssh-recovery"}`, false)
	write(root, "debian-12-amd64.json", string(recorded))
	gate(true)
	for _, outcome := range []string{"fail", "skip", ""} {
		if outcome == "" {
			delete(scenarios, "offline-ssh")
		} else {
			scenarios["offline-ssh"] = outcome
		}
		save("debian-12", "amd64")
		gate(false)
	}
	scenarios["offline-ssh"] = "pass"
	rows["target_assets"] = sourceDigest
	save("debian-12", "amd64")
	gate(false)
	rows["target_assets"] = targetDigest
	save("debian-12", "amd64")
	path := filepath.Join(root, "debian-12-amd64.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	gate(false)
	save("debian-12", "amd64")
	write(targetDir, "install.sh", "different installer bytes")
	gate(false)
}
