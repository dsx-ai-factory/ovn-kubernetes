// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urfave/cli/v2"

	kexec "k8s.io/utils/exec"
)

func TestValidateOVNInstanceConfig(t *testing.T) {
	tests := []struct {
		name    string
		config  DefaultConfig
		wantErr string
	}{
		{name: "defaults"},
		{name: "one character ID", config: DefaultConfig{InstanceID: "a", OvnChassisName: "a-node"}},
		{name: "numeric ID", config: DefaultConfig{InstanceID: "0", OvnChassisName: "0-node"}},
		{name: "maximum length ID", config: DefaultConfig{InstanceID: "a-234567", OvnChassisName: "a-234567-node"}},
		{name: "ID requires chassis", config: DefaultConfig{InstanceID: "blue"}, wantErr: "ovn-chassis-name is required"},
		{name: "long ID", config: DefaultConfig{InstanceID: "123456789", OvnChassisName: "blue-node"}, wantErr: "invalid instance-id"},
		{name: "uppercase ID", config: DefaultConfig{InstanceID: "Blue"}, wantErr: "invalid instance-id"},
		{name: "ID with underscore", config: DefaultConfig{InstanceID: "a_b"}, wantErr: "invalid instance-id"},
		{name: "ID with dot", config: DefaultConfig{InstanceID: "a.b"}, wantErr: "invalid instance-id"},
		{name: "ID with whitespace", config: DefaultConfig{InstanceID: "a b"}, wantErr: "invalid instance-id"},
		{name: "ID with leading hyphen", config: DefaultConfig{InstanceID: "-a"}, wantErr: "invalid instance-id"},
		{name: "ID with trailing hyphen", config: DefaultConfig{InstanceID: "a-"}, wantErr: "invalid instance-id"},
		{name: "chassis requires ID", config: DefaultConfig{OvnChassisName: "blue-node"}, wantErr: "instance-id is required"},
		{name: "unnamed instance zone override", config: DefaultConfig{CTZoneRange: "1-5000", ConntrackZone: 64000}},
		{name: "range ends at gateway base", config: DefaultConfig{CTZoneRange: "1-64000", ConntrackZone: 64000}, wantErr: "overlaps gateway conntrack zones 64000-64005"},
		{name: "range starts at reassembly zone", config: DefaultConfig{CTZoneRange: "64005-65535", ConntrackZone: 64000}, wantErr: "overlaps gateway conntrack zones 64000-64005"},
		{name: "range inside gateway block", config: DefaultConfig{CTZoneRange: "64004-64004", ConntrackZone: 64000}, wantErr: "overlaps gateway conntrack zones 64000-64005"},
		{name: "range spans gateway block", config: DefaultConfig{CTZoneRange: "1-65535", ConntrackZone: 64000}, wantErr: "overlaps gateway conntrack zones 64000-64005"},
		{name: "range just below gateway block", config: DefaultConfig{CTZoneRange: "1-63999", ConntrackZone: 64000}},
		{name: "range just above gateway block", config: DefaultConfig{CTZoneRange: "64006-65535", ConntrackZone: 64000}},
		{name: "last possible gateway block", config: DefaultConfig{CTZoneRange: "65535-65535", ConntrackZone: 65530}, wantErr: "overlaps gateway conntrack zones 65530-65535"},
		{name: "gateway block exceeds zone space", config: DefaultConfig{CTZoneRange: "1-100", ConntrackZone: 65531}, wantErr: "invalid conntrack-zone"},
		{name: "negative gateway base", config: DefaultConfig{CTZoneRange: "1-100", ConntrackZone: -1}, wantErr: "invalid conntrack-zone"},
		{name: "single zone", config: DefaultConfig{CTZoneRange: "65535-65535"}},
		{name: "decimal leading zeros", config: DefaultConfig{CTZoneRange: "00008-00009"}},
		{name: "zero zone", config: DefaultConfig{CTZoneRange: "0-1"}, wantErr: "invalid ct-zone-range"},
		{name: "reversed range", config: DefaultConfig{CTZoneRange: "200-100"}, wantErr: "invalid ct-zone-range"},
		{name: "zone overflow", config: DefaultConfig{CTZoneRange: "1-65536"}, wantErr: "invalid ct-zone-range"},
		{name: "integer overflow", config: DefaultConfig{CTZoneRange: "1-18446744073709551617"}, wantErr: "invalid ct-zone-range"},
		{name: "missing max", config: DefaultConfig{CTZoneRange: "1-"}, wantErr: "invalid ct-zone-range"},
		{name: "missing min", config: DefaultConfig{CTZoneRange: "-100"}, wantErr: "invalid ct-zone-range"},
		{name: "no separator", config: DefaultConfig{CTZoneRange: "100"}, wantErr: "invalid ct-zone-range"},
		{name: "extra separator", config: DefaultConfig{CTZoneRange: "1-2-3"}, wantErr: "invalid ct-zone-range"},
		{name: "negative zone", config: DefaultConfig{CTZoneRange: "-1-100"}, wantErr: "invalid ct-zone-range"},
		{name: "explicit positive sign", config: DefaultConfig{CTZoneRange: "+1-100"}, wantErr: "invalid ct-zone-range"},
		{name: "nondecimal zone", config: DefaultConfig{CTZoneRange: "0x1-100"}, wantErr: "invalid ct-zone-range"},
		{name: "range whitespace", config: DefaultConfig{CTZoneRange: "1 - 100"}, wantErr: "invalid ct-zone-range"},
		{name: "trailing newline", config: DefaultConfig{CTZoneRange: "1-100\n"}, wantErr: "invalid ct-zone-range"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateOVNInstanceConfig(tt.config)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected validation error: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestOVNInstanceConfigSources(t *testing.T) {
	tests := []struct {
		name       string
		fileConfig string
		args       []string
		wantID     string
		wantRange  string
		wantErr    string
	}{
		{name: "defaults"},
		{name: "CLI default instance", args: []string{"--init-node=node", "--instance-id="}},
		{name: "CLI named instance", args: []string{"--instance-id=blue", "--ovn-chassis-name=blue-node"}, wantID: "blue"},
		{name: "file ID is ignored", fileConfig: "instance-id=blue\nct-zone-range=1-5000\n", args: []string{"--init-node=node"}, wantRange: "1-5000"},
		{name: "empty CLI ID ignores file ID", fileConfig: "instance-id=blue\n", args: []string{"--init-node=node", "--instance-id="}},
		{name: "CLI ID with conflicting file ID", fileConfig: "instance-id=red\n", args: []string{"--instance-id=blue", "--ovn-chassis-name=blue-node"}, wantID: "blue"},
		{name: "invalid CLI ID", args: []string{"--instance-id=b_lue"}, wantErr: "invalid instance-id"},
		{name: "CLI missing chassis", args: []string{"--instance-id=blue"}, wantErr: "ovn-chassis-name is required"},
		{name: "CLI missing ID", args: []string{"--ovn-chassis-name=blue-node"}, wantErr: "instance-id is required"},
		{name: "file missing ID", fileConfig: "ovn-chassis-name=blue-node\n", wantErr: "instance-id is required"},
		{name: "file supplies chassis for CLI ID", fileConfig: "ovn-chassis-name=blue-node\n", args: []string{"--instance-id=blue"}, wantID: "blue"},
		{name: "CLI default zone range", args: []string{"--ct-zone-range=100-200"}, wantRange: "100-200"},
		{name: "file default zone range", fileConfig: "ct-zone-range=100-200\n", wantRange: "100-200"},
		{name: "invalid CLI range", args: []string{"--ct-zone-range=200-100"}, wantErr: "invalid ct-zone-range"},
		{name: "invalid file range", fileConfig: "ct-zone-range=1-65536\n", wantErr: "invalid ct-zone-range"},
		{name: "validate merged zone range", fileConfig: "ct-zone-range=0-1\n", args: []string{"--instance-id=blue", "--ovn-chassis-name=blue-node", "--ct-zone-range=1-5000"}, wantID: "blue", wantRange: "1-5000"},
		{name: "CLI range overlaps file gateway", fileConfig: "conntrack-zone=5000\n", args: []string{"--ct-zone-range=5005-5100"}, wantErr: "overlaps gateway conntrack zones 5000-5005"},
		{name: "CLI gateway moves block away from file range", fileConfig: "ct-zone-range=64000-64005\n", args: []string{"--conntrack-zone=64010"}, wantRange: "64000-64005"},
		{name: "CLI can invalidate file", fileConfig: "ct-zone-range=100-200\n", args: []string{"--ct-zone-range=0-1"}, wantErr: "invalid ct-zone-range"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := PrepareTestConfig(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := PrepareTestConfig(); err != nil {
					t.Error(err)
				}
			})
			dir := t.TempDir()
			configPath := filepath.Join(dir, "ovn.conf")
			if err := os.WriteFile(configPath, []byte("[default]\n"+tt.fileConfig), 0600); err != nil {
				t.Fatal(err)
			}
			app := cli.NewApp()
			app.Flags = Flags
			app.Action = func(ctx *cli.Context) error {
				_, err := InitConfigSa(ctx, kexec.New(), dir, nil)
				return err
			}
			err := app.Run(append([]string{"test", "--config-file=" + configPath}, tt.args...))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected configuration error: %v", err)
			}
			if Default.InstanceID != tt.wantID {
				t.Fatalf("expected instance ID %q, got %q", tt.wantID, Default.InstanceID)
			}
			if Default.CTZoneRange != tt.wantRange {
				t.Fatalf("expected zone range %q, got %q", tt.wantRange, Default.CTZoneRange)
			}
		})
	}
}
