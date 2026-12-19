// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/containernetworking/cni/pkg/invoke"
	cnitypes "github.com/containernetworking/cni/pkg/types"
	"github.com/urfave/cli/v2"

	kexec "k8s.io/utils/exec"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/config"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

var nodeCNIConfigPath = "/etc/cni/net.d/" + config.CNIConfFileName

type readinessConfig struct {
	ovnRunDir string
	ovsRunDir string
}

type readinessFunc func(string, readinessConfig) error

var callbacks = map[string]readinessFunc{
	"ovn-controller": ovnControllerReadiness,
	"ovnnb-db":       ovnNBDBReadiness,
	"ovnsb-db":       ovnSBDBReadiness,
	"ovn-northd":     ovnNorthdReadiness,
	"ovs-daemons":    ovsDaemonsReadiness,
	"ovnkube-node":   ovnNodeReadiness,
}

var daemonPIDPattern = regexp.MustCompile(`^[1-9][0-9]*$`)

func controlSocketForPID(runDir, daemon string) (string, error) {
	pid, err := os.ReadFile(filepath.Join(runDir, daemon+".pid"))
	if err != nil {
		return "", fmt.Errorf("failed to get pid for %s process: %v", daemon, err)
	}
	pidStr := strings.TrimSpace(string(pid))
	if !daemonPIDPattern.MatchString(pidStr) {
		return "", fmt.Errorf("invalid pid for %s: expected a positive decimal PID", daemon)
	}
	return filepath.Join(runDir, fmt.Sprintf("%s.%s.ctl", daemon, pidStr)), nil
}

func controlSocket(runDir, socket string) string {
	return filepath.Join(runDir, socket)
}

func databaseSocketURL(runDir, database string) string {
	return fmt.Sprintf("unix:%s", filepath.Join(runDir, database))
}

func ovnControllerReadiness(target string, cfg readinessConfig) error {
	controllerTarget := target
	if cfg.ovnRunDir != "" {
		var err error
		controllerTarget, err = controlSocketForPID(cfg.ovnRunDir, "ovn-controller")
		if err != nil {
			return err
		}
	}
	// Check if ovn-controller is connected to OVN SB
	output, _, err := util.RunOVSAppctlWithTimeout(5, "-t", controllerTarget, "connection-status")
	if err != nil {
		return fmt.Errorf("failed getting connection status of %q: (%v)", controllerTarget, err)
	} else if output != "connected" {
		return fmt.Errorf("%q is not connected to OVN SB database, status: (%s)", controllerTarget, output)
	}
	result, _, err := util.RunOVSAppctlWithTimeout(5, "-t", controllerTarget, "coverage/read-counter", "lflow_run")
	if err != nil {
		return fmt.Errorf("failed getting coverage/read-counter of %q: (%v)", controllerTarget, err)
	} else if result == "0" {
		return fmt.Errorf("%q has not completed logical flows processing yet", controllerTarget)
	}

	// OVS may run outside the controller container's PID namespace, where
	// ovs-appctl's daemon-name lookup cannot validate the host PID file locks.
	// Preserve the controller probe's explicit host sockets by default; the
	// standalone ovs-daemons probe retains its daemon-name defaults.
	if cfg.ovsRunDir == "" {
		cfg.ovsRunDir = config.OvsPaths.RunDir
	}
	return ovsDaemonsReadiness("", cfg)
}

func ovnNBDBReadiness(target string, cfg readinessConfig) error {
	var err error
	var output string

	// 1. Check if the OVN NB process is running.
	// 2. Check if OVN NB process is listening on the port that it is supposed to
	if cfg.ovnRunDir != "" {
		_, _, err = util.RunOVNAppctlWithTimeout(5, "-t", controlSocket(cfg.ovnRunDir, "ovnnb_db.ctl"), "ovsdb-server/list-dbs")
	} else {
		_, _, err = util.RunOVNNBAppCtlWithTimeout(5, "ovsdb-server/list-dbs")
	}
	if err != nil {
		return fmt.Errorf("failed connecting to %q: (%v)", target, err)
	}
	nbctlArgs := []string{"--data=bare", "--no-heading", "--columns=target", "find", "connection", "target!=_"}
	if cfg.ovnRunDir != "" {
		nbctlArgs = append([]string{fmt.Sprintf("--db=%s", databaseSocketURL(cfg.ovnRunDir, "ovnnb_db.sock"))}, nbctlArgs...)
	}
	output, _, err = util.RunOVNNbctlWithTimeout(5, nbctlArgs...)
	if err != nil {
		return fmt.Errorf("%s is not ready: (%v)", target, err)
	}

	// If the OVN NB is listening only on unix sockets then the 'output' will be empty
	if strings.HasPrefix(output, "ptcp") || strings.HasPrefix(output, "pssl") || output == "" {
		return nil
	}
	return fmt.Errorf("%s is not setup for passive connection: %v", target, output)
}

func ovnSBDBReadiness(target string, cfg readinessConfig) error {
	var err error
	var output string

	// 1. Check if the OVN SB process is running.
	// 2. Check if OVN SB process is listening on the port that it is supposed to
	if cfg.ovnRunDir != "" {
		_, _, err = util.RunOVNAppctlWithTimeout(5, "-t", controlSocket(cfg.ovnRunDir, "ovnsb_db.ctl"), "ovsdb-server/list-dbs")
	} else {
		_, _, err = util.RunOVNSBAppCtl("--timeout=5", "ovsdb-server/list-dbs")
	}
	if err != nil {
		return fmt.Errorf("failed connecting to %q: (%v)", target, err)
	}
	sbctlArgs := []string{"--data=bare", "--no-heading", "--columns=target", "find", "connection", "target!=_"}
	if cfg.ovnRunDir != "" {
		sbctlArgs = append([]string{fmt.Sprintf("--db=%s", databaseSocketURL(cfg.ovnRunDir, "ovnsb_db.sock"))}, sbctlArgs...)
	}
	output, _, err = util.RunOVNSbctlWithTimeout(5, sbctlArgs...)
	if err != nil {
		return fmt.Errorf("%s is not ready: (%v)", target, err)
	}

	// If the OVN SB is listening only on unix sockets then the 'output' will be empty
	if strings.HasPrefix(output, "ptcp") || strings.HasPrefix(output, "pssl") || output == "" {
		return nil
	}
	return fmt.Errorf("%s is not setup for passive connection: %v", target, output)
}

func ovnNorthdReadiness(target string, cfg readinessConfig) error {
	northdTarget := target
	if cfg.ovnRunDir != "" {
		var err error
		northdTarget, err = controlSocketForPID(cfg.ovnRunDir, "ovn-northd")
		if err != nil {
			return err
		}
	}
	stdout, _, err := util.RunOVNAppctlWithTimeout(5, "-t", northdTarget, "status")
	if err != nil {
		return fmt.Errorf("failed to get status from %s: (%v)", northdTarget, err)
	} else if strings.HasPrefix(stdout, "Status") {
		output := strings.Split(stdout, ":")
		status := strings.TrimSpace(output[1])
		if status != "active" && status != "paused" && status != "standby" {
			return fmt.Errorf("%s status is not active or passive or standby", northdTarget)
		}
	} else {
		return fmt.Errorf("failed to get status from %s", northdTarget)
	}
	nbConnectionStatus, _, err := util.RunOVNAppctlWithTimeout(5, "-t", northdTarget, "nb-connection-status")
	if err != nil {
		return fmt.Errorf("failed to get nb-connection-status from %s: (%v)", northdTarget, err)
	} else if nbConnectionStatus != "connected" {
		return fmt.Errorf("%s nb-connection-status is %s", northdTarget, nbConnectionStatus)
	}
	sbConnectionStatus, _, err := util.RunOVNAppctlWithTimeout(5, "-t", northdTarget, "sb-connection-status")
	if err != nil {
		return fmt.Errorf("failed to get sb-connection-status from %s: (%v)", northdTarget, err)
	} else if sbConnectionStatus != "connected" {
		return fmt.Errorf("%s sb-connection-status is %s", northdTarget, sbConnectionStatus)
	}
	return nil
}

func ovsAppctlTarget(cfg readinessConfig, daemon string) (string, error) {
	if cfg.ovsRunDir == "" {
		return daemon, nil
	}
	return controlSocketForPID(cfg.ovsRunDir, daemon)
}

func ovsDBServerReadiness(cfg readinessConfig) error {
	target, err := ovsAppctlTarget(cfg, "ovsdb-server")
	if err != nil {
		return err
	}
	_, _, err = util.RunOVSAppctlWithTimeout(5, "-t", target, "ovsdb-server/list-dbs")
	if err != nil {
		return fmt.Errorf("failed retrieving list of databases from ovsdb-server: %v", err)
	}
	return nil
}

func ovsVSwitchdReadiness(cfg readinessConfig) error {
	target, err := ovsAppctlTarget(cfg, "ovs-vswitchd")
	if err != nil {
		return err
	}
	_, _, err = util.RunOVSAppctlWithTimeout(5, "-t", target, "ofproto/list")
	if err != nil {
		return fmt.Errorf("failed to retrieve ofproto instances from ovs-vswitchd: %v", err)
	}
	return nil
}

func ovsDaemonsReadiness(_ string, cfg readinessConfig) error {
	if err := ovsDBServerReadiness(cfg); err != nil {
		return err
	}
	return ovsVSwitchdReadiness(cfg)
}

func ovnNodeReadiness(_ string, _ readinessConfig) error {
	return checkCNIReadiness(nodeCNIConfigPath, "/usr/libexec/cni")
}

func checkCNIReadiness(confFile, pluginDir string) error {
	conf, err := os.ReadFile(confFile)
	if err != nil {
		return fmt.Errorf("reading CNI configuration: %w", err)
	}

	// The config can survive a restart. STATUS also checks the running CNI server.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := invoke.ExecPluginWithoutResult(ctx, pluginDir+"/ovn-k8s-cni-overlay", conf,
		&invoke.Args{Command: "STATUS", Path: pluginDir}, nil); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("CNI STATUS timed out: %w", ctx.Err())
		}
		// A DPU-not-ready reply still proves the CNI server is running.
		// Other errors can occur before the plugin contacts the server.
		const cniStatusNotReady = 50
		var cniErr *cnitypes.Error
		if errors.As(err, &cniErr) && cniErr.Code == cniStatusNotReady {
			return nil
		}
		return fmt.Errorf("CNI STATUS failed: %w", err)
	}
	return nil
}

// ReadinessProbeCommand runs readiness probes against various targets
var ReadinessProbeCommand = cli.Command{
	Name:  "readiness-probe",
	Usage: "check readiness of the specified target daemon",
	Flags: []cli.Flag{
		&cli.StringFlag{
			Name:    "target",
			Aliases: []string{"t"},
			Usage:   "target daemon to check for readiness",
		},
		&cli.StringFlag{
			Name:  "ovn-run-dir",
			Usage: "OVN daemon run directory that contains OVN pid and control socket files",
		},
		&cli.StringFlag{
			Name:  "ovs-run-dir",
			Usage: "OVS daemon run directory that contains OVS pid and control socket files",
		},
	},
	Action: func(ctx *cli.Context) error {
		target := ctx.String("target")
		if err := util.SetExec(kexec.New()); err != nil {
			return err
		}
		if cbfunc, ok := callbacks[target]; ok {
			return cbfunc(target, readinessConfig{
				ovnRunDir: ctx.String("ovn-run-dir"),
				ovsRunDir: ctx.String("ovs-run-dir"),
			})
		}
		return fmt.Errorf("incorrect target specified")
	},
}
