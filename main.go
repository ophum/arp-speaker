package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"syscall"

	cli "github.com/urfave/cli/v3"

	"github.com/mdlayher/arp"
	"github.com/mdlayher/ethernet"
)

func main() {
	if err := run(); err != nil {
		slog.Error("failed to run arp-speaker", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cmd := cli.Command{
		Name:  "arp-speaker",
		Usage: "ARP speaker application",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:  "interface",
				Usage: "Network interface to use",
			},
			&cli.StringSliceFlag{
				Name:  "vip",
				Usage: "List of VIP addresses to use",
			},
		},
		Action: action,
	}
	return cmd.Run(ctx, os.Args)
}

func action(ctx context.Context, c *cli.Command) error {
	ifaceName := c.String("interface")
	vipStrs := c.StringSlice("vip")

	var vips []netip.Addr
	for _, vipStr := range vipStrs {
		ip, err := netip.ParseAddr(vipStr)
		if err != nil {
			return fmt.Errorf("invalid VIP address: %s", vipStr)
		}
		vips = append(vips, ip)
	}

	slog.Info("Starting ARP speaker", "interface", ifaceName, "vips", vipStrs)

	iface, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return fmt.Errorf("failed to get interface %s: %w", ifaceName, err)
	}

	client, err := arp.Dial(iface)
	if err != nil {
		return fmt.Errorf("failed to dial ARP on interface %s: %w", ifaceName, err)
	}

	go func() {
		<-ctx.Done()
		client.Close()
	}()
	for {
		pkt, eth, err := client.Read()
		if err != nil {
			switch {
			case errors.Is(err, io.EOF), errors.Is(err, os.ErrClosed):
				break
			default:
				return fmt.Errorf("failed to read ARP packet: %w", err)
			}
		}

		slog.Info("Received ARP packet", "who-has", pkt.TargetIP, "tellIP", pkt.SenderIP, "tellMAC", hex.EncodeToString(pkt.SenderHardwareAddr))
		if pkt.Operation != arp.OperationRequest {
			continue
		}

		if !bytes.Equal(eth.Destination, ethernet.Broadcast) && !bytes.Equal(eth.Destination, iface.HardwareAddr) {
			continue
		}

		slog.Info("Received ARP packet", "who-has", pkt.TargetIP, "tellIP", pkt.SenderIP, "tellMAC", hex.EncodeToString(pkt.SenderHardwareAddr))

		if !slices.Contains(vips, pkt.TargetIP) {
			continue
		}

		slog.Info("Responding to ARP request", "who-has", pkt.TargetIP, "tellIP", pkt.SenderIP, "tellMAC", hex.EncodeToString(pkt.SenderHardwareAddr))
		if err := client.Reply(pkt, iface.HardwareAddr, pkt.TargetIP); err != nil {
			return fmt.Errorf("failed to send ARP reply: %w", err)
		}
	}
}
