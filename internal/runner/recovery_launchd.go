// Registers one opt-in supervisor recovery agent per runtime directory on macOS.
package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

func recoveryAgentLabel(root string) string {
	digest := sha256.Sum256([]byte(root))
	return fmt.Sprintf("dev.bettertomorrow.rundevrun.recovery.%x", digest[:12])
}

func (r *Runner) ensureRecoveryAgent(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return &Error{"CONFIG_INVALID", fmt.Errorf("recover_supervisor requires macOS")}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	root, err := filepath.EvalSymlinks(r.Store.Root)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	label := recoveryAgentLabel(root)
	target := domain + "/" + label
	loaded := func() bool {
		return exec.CommandContext(ctx, "/bin/launchctl", "print", target).Run() == nil
	}
	if loaded() {
		return nil
	}
	binary := r.Executable
	if binary == "" {
		binary, err = os.Executable()
		if err != nil {
			return err
		}
	}
	binary, err = filepath.Abs(binary)
	if err != nil {
		return err
	}
	if installed, err := exec.LookPath("rundevrun"); err == nil && filepath.IsAbs(installed) {
		current, curErr := os.Stat(binary)
		candidate, candidateErr := os.Stat(installed)
		if curErr == nil && candidateErr == nil && os.SameFile(current, candidate) {
			binary = installed
		}
	}
	var plist bytes.Buffer
	plist.WriteString(xml.Header + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict>`)
	plistString := func(value string) {
		plist.WriteString("<string>")
		xml.EscapeText(&plist, []byte(value))
		plist.WriteString("</string>")
	}
	plist.WriteString("<key>Label</key>")
	plistString(label)
	plist.WriteString("<key>KeepAlive</key><true/><key>ProgramArguments</key><array>")
	for _, arg := range []string{binary, "__rdr_recovery_agent", root} {
		plistString(arg)
	}
	plist.WriteString("</array><key>EnvironmentVariables</key><dict>")
	for _, key := range []string{"PATH", "XDG_CONFIG_HOME"} {
		if value := os.Getenv(key); value != "" {
			fmt.Fprintf(&plist, "<key>%s</key>", key)
			plistString(value)
		}
	}
	plist.WriteString("</dict></dict></plist>")
	file, err := os.CreateTemp(root, ".recovery-*.plist")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(plist.Bytes()); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	plistPath := filepath.Join(root, "recovery-agent.plist")
	if err := os.Rename(file.Name(), plistPath); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", domain, plistPath).CombinedOutput(); err != nil && !loaded() {
		return &Error{"PROCESS_FAILED", fmt.Errorf("load recovery LaunchAgent in %s: %w: %s", domain, err, bytes.TrimSpace(out))}
	}
	return nil
}
