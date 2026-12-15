package prereq

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ohcnetwork/care_desktop/app/internal/sys/proc"
)

var semverPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// parseRancherVersion reads the first X.Y.Z out of `rdctl version`, which
// prints "rdctl client version: 1.25.0, targeting server version: v1".
func parseRancherVersion(out []byte) string {
	return semverPattern.FindString(string(out))
}

// versionOlder reports whether have is an older X.Y.Z than want. Anything it
// cannot parse counts as not older, so an odd build never blocks setup.
func versionOlder(have, want string) bool {
	h, w := semverPattern.FindStringSubmatch(have), semverPattern.FindStringSubmatch(want)
	if h == nil || w == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(h[i])
		b, _ := strconv.Atoi(w[i])
		if a != b {
			return a < b
		}
	}
	return false
}

var rancherVersionCache struct {
	sync.Mutex
	path    string
	mod     time.Time
	version string
}

// installedRancherVersion asks the installed rdctl for its version, caching the
// answer until rdctl itself is replaced, since setup checks poll this.
func installedRancherVersion() string {
	rdctl := rdctlPath()
	if rdctl == "" {
		return ""
	}
	info, err := os.Stat(rdctl)
	if err != nil {
		return ""
	}
	c := &rancherVersionCache
	c.Lock()
	defer c.Unlock()
	if c.path == rdctl && c.mod.Equal(info.ModTime()) {
		return c.version
	}
	ctx, cancel := context.WithTimeout(context.Background(), rancherStateTimeout)
	defer cancel()
	out, err := proc.CommandContext(ctx, rdctl, "version").Output()
	if err != nil {
		return ""
	}
	c.path, c.mod, c.version = rdctl, info.ModTime(), parseRancherVersion(out)
	return c.version
}

// RancherOutdated returns the installed Rancher Desktop version when it is
// older than the one this release pins, and "" otherwise. Rancher Desktop
// 1.24.0, for one, stops answering Docker on Windows a minute after it starts.
func (pr *Provisioner) RancherOutdated() string {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return ""
	}
	if pr.pins == nil || pr.pins.RancherVersion == "" || !rancherDesktopInstalled() {
		return ""
	}
	if runtime.GOOS == "windows" && perUserRancher(windowsRancherDesktopExe()) {
		// CARE's elevated MSI installs for all users, and the per-user copy would
		// still be found first, so the update could never clear this check.
		return ""
	}
	if have := installedRancherVersion(); versionOlder(have, pr.pins.RancherVersion) {
		return have
	}
	return ""
}

func (pr *Provisioner) RancherOutdatedStatus(have string) Status {
	return Status{OK: false, Message: fmt.Sprintf("Rancher Desktop %s is installed, but CARE needs %s; "+
		"older versions can stop answering Docker partway through setup.", have, pr.pins.RancherVersion)}
}

func (pr *Provisioner) RancherUpdatePlan(have string) ToolPlan {
	p := pr.dockerInstallPlan()
	if p.Action != ActionInstall {
		return p
	}
	p.Label = "Update Rancher Desktop"
	verb := "Windows will ask for permission"
	if runtime.GOOS == "darwin" {
		verb = "You'll be asked for this Mac's password"
	}
	p.Detail = fmt.Sprintf("Quits Rancher Desktop %s, then downloads %s and installs it over it. %s. "+
		"Keep this computer connected to the internet.", have, pr.pins.RancherVersion, verb)
	return p
}

// stopRancherForUpdate quits a running Rancher Desktop so its installer can
// replace it: the macOS copy would land under a running app, and the MSI
// cannot replace files Rancher Desktop still holds open.
func (pr *Provisioner) stopRancherForUpdate() {
	if !rancherDesktopRunning() {
		return
	}
	rdctl := rdctlPath()
	if rdctl == "" {
		return
	}
	pr.logln("Quitting Rancher Desktop so it can be updated...")
	if err := pr.launcher().RunLauncher(rancherCommandTimeout, rdctl, "shutdown"); err != nil {
		pr.logln("Warning: could not quit Rancher Desktop before updating it: " + strings.TrimSpace(err.Error()))
	}
	time.Sleep(rancherRestartPause)
}

func perUserRancher(exe string) bool {
	base := os.Getenv("LOCALAPPDATA")
	if exe == "" || base == "" {
		return false
	}
	rel, err := filepath.Rel(base, exe)
	return err == nil && !strings.HasPrefix(rel, "..")
}
