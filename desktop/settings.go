// Package desktop serves Ada's data to the owner's browser and desktop apps.
package desktop

import (
	"fmt"
	"net/netip"
)

// DefaultListen is loopback: only programs on this computer can connect.
const DefaultListen = "127.0.0.1:8095"

type Settings struct {
	Enabled      bool   `json:"enabled"`
	Listen       string `json:"listen"`
	AllowNetwork bool   `json:"allow_network"`
}

func (s Settings) Validate() error {
	if s.Listen == "" {
		return nil
	}
	addr, err := netip.ParseAddrPort(s.Listen)
	if err != nil {
		return fmt.Errorf("desktop.listen must be an IP address and port such as %s", DefaultListen)
	}
	if !addr.Addr().Unmap().IsLoopback() && !s.AllowNetwork {
		return fmt.Errorf("desktop.listen %s is not loopback: set desktop.allow_network to open it to the network", s.Listen)
	}
	return nil
}
