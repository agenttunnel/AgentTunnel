package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/transport"
)

func init() {
	Register(Command{
		Name:    "devices",
		Summary: "List the laptops and phones paired with this daemon, or unpair one",
		Usage:   "agenttunnel devices list | agenttunnel devices unpair <clientId>|--all",
		Subcommands: []Command{
			{
				Name:    "list",
				Summary: "List paired devices",
				Usage:   "agenttunnel devices list",
				Run:     runDevicesList,
			},
			{
				Name:    "unpair",
				Summary: "Revoke one paired device, or all of them",
				Usage:   "agenttunnel devices unpair <clientId>|--all",
				Run:     runDevicesUnpair,
			},
		},
	})
}

type devicesReply struct {
	Devices []transport.RelayDevice `json:"devices"`
}

func runDevicesList(ctx context.Context, env *Env, args []string) error {
	if len(args) != 0 {
		return usageError("usage: agenttunnel devices list")
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	devices, err := listDevices(ctx, c)
	if err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(devices)
	}
	if len(devices) == 0 {
		fmt.Fprintln(env.Out, "No paired devices.")
		return nil
	}
	return renderDevices(env.Out, devices)
}

func listDevices(ctx context.Context, c cliCaller) ([]transport.RelayDevice, error) {
	var out devicesReply
	if err := c.Call(ctx, "relay.devices.list", nil, &out); err != nil {
		return nil, err
	}
	return out.Devices, nil
}

func renderDevices(w io.Writer, devices []transport.RelayDevice) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CLIENT ID\tNAME\tPAIRED")
	for _, d := range devices {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", d.ClientID, d.Name, d.PairedAt.Local().Format(time.DateOnly))
	}
	return tw.Flush()
}

func runDevicesUnpair(ctx context.Context, env *Env, args []string) error {
	const usage = "usage: agenttunnel devices unpair <clientId>|--all"
	if len(args) != 1 || strings.HasPrefix(args[0], "-") && args[0] != "--all" {
		return usageError(usage)
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := unpairDevice(ctx, c, args[0]); err != nil {
		return err
	}
	if args[0] == "--all" {
		fmt.Fprintln(env.Out, "Unpaired every device. Their saved tokens no longer work.")
		return nil
	}
	fmt.Fprintf(env.Out, "Unpaired %s. Its saved token no longer works.\n", args[0])
	return nil
}

// unpairDevice revokes one device by id, or every device for "--all".
func unpairDevice(ctx context.Context, c cliCaller, target string) error {
	params := map[string]any{"clientId": target}
	if target == "--all" {
		params = map[string]any{"all": true}
	}
	return c.Call(ctx, "relay.unpair", params, nil)
}
