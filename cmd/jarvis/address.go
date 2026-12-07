package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"jarvis/internal/remote"
)

type addressChoice struct {
	ip     netip.Addr
	device string
}

func listenAddress(args []string, saved string, in *bufio.Reader) (string, error) {
	if len(args) > 0 {
		raw := args[0]
		if ip, err := netip.ParseAddr(raw); err == nil {
			raw = netip.AddrPortFrom(ip, 7443).String()
		}
		return remote.Endpoint(raw)
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	var choices []addressChoice
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			return "", err
		}
		for _, a := range addrs {
			p, e := netip.ParsePrefix(a.String())
			if e == nil && p.Addr().IsGlobalUnicast() {
				choices = append(choices, addressChoice{p.Addr().Unmap(), iface.Name})
			}
		}
	}
	sort.Slice(choices, func(i, j int) bool { return choices[i].ip.Less(choices[j].ip) })
	if len(choices) == 0 {
		return "", errors.New("no active LAN or VPN interface address found")
	}
	old, _ := netip.ParseAddrPort(saved)
	index := 0
	for i, c := range choices {
		if c.ip == old.Addr() {
			index = i
		}
	}
	// Pipes accept a menu number. A terminal also supports cursor keys.
	stty := func(arg ...string) *exec.Cmd { cmd := exec.Command("stty", arg...); cmd.Stdin = os.Stdin; return cmd }
	settings, ttyErr := stty("-g").Output()
	tty := ttyErr == nil
	if tty {
		if err := stty("-icanon", "-echo", "min", "1", "time", "0").Run(); err != nil {
			return "", err
		}
		restore := strings.TrimSpace(string(settings))
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
		defer func() { signal.Stop(stop); close(stop); stty(restore).Run() }()
		go func() {
			if _, ok := <-stop; ok {
				stty(restore).Run()
				os.Exit(1)
			}
		}()
	}
	index, err = chooseAddress(in, os.Stderr, choices, index, tty)
	if err != nil {
		return "", err
	}
	port := uint16(7443)
	if choices[index].ip == old.Addr() {
		port = old.Port()
	}
	return netip.AddrPortFrom(choices[index].ip, port).String(), nil
}

func chooseAddress(in *bufio.Reader, out io.Writer, choices []addressChoice, index int, tty bool) (int, error) {
	if tty {
		fmt.Fprintln(out, "Select an address for remote access (↑/↓, then Enter):")
	} else {
		fmt.Fprintln(out, "Select an address for remote access:")
	}
	draw := func() {
		for i, c := range choices {
			mark := " "
			if i == index {
				mark = ">"
			}
			fmt.Fprintf(out, "%s %d) %-39s  %s\n", mark, i+1, c.ip, c.device)
		}
	}
	draw()
	if !tty {
		fmt.Fprintf(out, "Choice [%d]: ", index+1)
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return 0, err
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return index, nil
		}
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > len(choices) {
			return 0, errors.New("select a listed address number")
		}
		return n - 1, nil
	}
	for {
		b, err := in.ReadByte()
		if err != nil {
			return 0, err
		}
		switch b {
		case '\r', '\n':
			return index, nil
		case 27:
			seq, e := in.ReadByte()
			if e != nil {
				return 0, e
			}
			if seq != '[' {
				continue
			}
			key, e := in.ReadByte()
			if e != nil {
				return 0, e
			}
			if key == 'A' {
				index = (index + len(choices) - 1) % len(choices)
			} else if key == 'B' {
				index = (index + 1) % len(choices)
			} else {
				continue
			}
			fmt.Fprintf(out, "\033[%dA", len(choices))
			draw()
		}
	}
}
