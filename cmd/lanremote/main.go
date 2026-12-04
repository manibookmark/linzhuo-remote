package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"sort"
	"strings"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/viewer"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		usage()
		return nil
	}
	switch args[0] {
	case "host":
		flags := flag.NewFlagSet("host", flag.ContinueOnError)
		listen := flags.String("listen", "", "局域网 IPv4 和端口。只有一个局域网地址时，自动选用该地址和 48731 端口")
		ffmpeg := flags.String("ffmpeg", "ffmpeg", "FFmpeg 可执行文件路径")
		encoder := flags.String("encoder", "auto", "视频编码器，默认优先探测硬件编码")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("host 收到了额外参数，请运行 linzhuo host --help")
		}
		address, err := hostAddress(*listen)
		if err != nil {
			return err
		}
		return host.Serve(ctx, host.Options{Listen: address, FFmpeg: *ffmpeg, Encoder: *encoder}, os.Stdout, log.New(os.Stderr, "", log.Ltime))
	case "view":
		flags := flag.NewFlagSet("view", flag.ContinueOnError)
		port := flags.Uint("port", 0, "本机主控页面端口，默认自动选择")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *port > 65535 || flags.NArg() != 0 {
			return errors.New("主控端参数无效，请运行 linzhuo view --help")
		}
		return viewer.Serve(ctx, uint16(*port), os.Stdout)
	case "help", "--help", "-h":
		usage()
		return nil
	default:
		return errors.New("未知命令，请运行 linzhuo --help")
	}
}

func usage() {
	fmt.Print("邻桌 Linzhuo · 局域网远控\n\n  linzhuo host   在被控电脑上开启配对\n  linzhuo view   在主控电脑上打开本机操作入口\n\n运行 linzhuo host --help 或 linzhuo view --help 查看选项。\n")
}

func hostAddress(listen string) (netip.AddrPort, error) {
	if listen != "" {
		addr, err := netip.ParseAddrPort(listen)
		if err != nil || !pairing.IsLocal(addr.Addr()) {
			return netip.AddrPort{}, errors.New("--listen 需要局域网 IPv4 和端口，例如 192.168.1.20:48731")
		}
		return addr, nil
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return netip.AddrPort{}, err
	}
	var addresses []string
	for _, nic := range interfaces {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
			continue
		}
		local, err := nic.Addrs()
		if err != nil {
			continue
		}
		for _, address := range local {
			prefix, err := netip.ParsePrefix(address.String())
			if err == nil && prefix.Addr().Is4() && prefix.Addr().IsPrivate() {
				addresses = append(addresses, prefix.Addr().String())
			}
		}
	}
	sort.Strings(addresses)
	switch len(addresses) {
	case 0:
		return netip.AddrPort{}, errors.New("未找到局域网 IPv4，请确认有线或 Wi-Fi 已连接，或用 --listen 指定地址")
	case 1:
		return netip.AddrPortFrom(netip.MustParseAddr(addresses[0]), 48731), nil
	default:
		return netip.AddrPort{}, fmt.Errorf("检测到多个地址（%s），请用 --listen 指定两台设备互通的地址和端口", strings.Join(addresses, "、"))
	}
}
