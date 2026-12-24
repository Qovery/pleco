package common

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestScalewayLBOrphanFlag(t *testing.T) {
	cmd := &cobra.Command{}
	initScalewayFlags(cmd)

	flag := cmd.Flags().Lookup("enable-lb-orphan")
	if flag == nil {
		t.Fatal("--enable-lb-orphan is not defined")
	}
	if flag.Shorthand != "" || flag.DefValue != "false" {
		t.Errorf("--enable-lb-orphan: shorthand %q, default %s; want long only, off by default", flag.Shorthand, flag.DefValue)
	}
	if got := checkScalewayEnvVars(cmd); len(got) != 0 {
		t.Errorf("credentials required with every flag off: %v", got)
	}

	if err := cmd.Flags().Set("enable-lb-orphan", "true"); err != nil {
		t.Fatal(err)
	}
	if got := checkScalewayEnvVars(cmd); len(got) != 2 {
		t.Errorf("checkScalewayEnvVars() = %v, want the Scaleway credentials with --enable-lb-orphan", got)
	}
}

func TestScalewayZoneCleanupFlags(t *testing.T) {
	for _, name := range []string{"enable-server", "enable-instance-ip", "enable-gateway"} {
		t.Run(name, func(t *testing.T) {
			cmd := &cobra.Command{}
			initScalewayFlags(cmd)

			flag := cmd.Flags().Lookup(name)
			if flag == nil {
				t.Fatalf("--%s is not defined", name)
			}
			if flag.Shorthand != "" || flag.DefValue != "false" {
				t.Errorf("--%s: shorthand %q, default %s; want long only, off by default", name, flag.Shorthand, flag.DefValue)
			}
			if got := checkScalewayEnvVars(cmd); len(got) != 0 {
				t.Errorf("credentials required with every flag off: %v", got)
			}

			if err := cmd.Flags().Set(name, "true"); err != nil {
				t.Fatal(err)
			}
			if got := checkScalewayEnvVars(cmd); len(got) != 2 {
				t.Errorf("checkScalewayEnvVars() = %v, want the Scaleway credentials with --%s", got, name)
			}
		})
	}
}
