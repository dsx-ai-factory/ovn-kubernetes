// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	kexec "k8s.io/utils/exec"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
)

func TestPublishDPUSerialRequiresDPUHostMode(t *testing.T) {
	original := OvnKubeNode
	t.Cleanup(func() { OvnKubeNode = original })
	for _, mode := range []string{types.NodeModeDPUHost, types.NodeModeDPU, types.NodeModeFull} {
		t.Run(mode, func(t *testing.T) {
			// Publication is a host responsibility. Reject an explicit request
			// in either of the other modes so a mistaken flag cannot silently
			// appear to enable per-DPU bindings.
			OvnKubeNode = OvnKubeNodeConfig{Mode: mode, PublishDPUSerial: true}
			err := completeOvnKubeNodeConfig()
			if mode == types.NodeModeDPUHost {
				require.NoError(t, err, "enable serial publication in dpu-host mode")
			} else {
				require.ErrorContainsf(t, err, "publish-dpu-serial requires dpu-host mode", "reject serial publication in %s mode", mode)
			}
		})
	}
}

func TestPublishDPUSerialConfiguration(t *testing.T) {
	for _, source := range []string{"default", "command line", "config file"} {
		t.Run(source, func(t *testing.T) {
			// The daemon should continue to work in dpu-host mode when serial
			// publication is left disabled. Check that configuration is accepted
			// both without --publish-dpu-serial and when publication is enabled
			// through either --publish-dpu-serial on the command line or
			// publish-dpu-serial=true in the [ovnkubenode] config file section.
			require.NoError(t, PrepareTestConfig(), "initialize test configuration")
			t.Cleanup(func() { require.NoError(t, PrepareTestConfig(), "reset configuration after test") })
			app := cli.NewApp()
			app.Flags = Flags
			args := []string{"test", "--ovnkube-node-mode=dpu-host",
				"--ovnkube-node-mgmt-port-dp-resource-name=example.com/dpu"}
			switch source {
			case "command line":
				args = append(args, "--publish-dpu-serial")
			case "config file":
				configFile := filepath.Join(t.TempDir(), "ovn.conf")
				require.NoError(t, os.WriteFile(configFile, []byte("[ovnkubenode]\npublish-dpu-serial=true\n"), 0600), "write serial publication setting to ovn.conf")
				args = append(args, "--config-file="+configFile)
			}
			app.Action = func(ctx *cli.Context) error {
				_, err := InitConfig(ctx, kexec.New(), nil)
				return err
			}

			require.NoError(t, app.Run(args), "load dpu-host configuration")
			require.Equalf(t, source != "default", OvnKubeNode.PublishDPUSerial, "serial publication setting from %s", source)
		})
	}
}
