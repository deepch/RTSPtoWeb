//go:build ignore

// Run with go run test/ui/turn.go for the relay.cjs browser check.
// Only loopback clients and peers can use this disposable fixture.
package main

import (
	"log"
	"net"
	"os"
	"os/signal"

	"github.com/pion/turn/v5"
)

func main() {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:18347")
	if err != nil {
		log.Fatal(err)
	}
	server, err := turn.NewServer(turn.ServerConfig{
		Realm: "local",
		AuthHandler: func(r *turn.RequestAttributes) (string, []byte, bool) {
			return "demo", turn.GenerateAuthKey("demo", "local", "example"), r.Username == "demo"
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn:            conn,
			PermissionHandler:     func(_ net.Addr, ip net.IP) bool { return ip.IsLoopback() },
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP("127.0.0.1"), Address: "127.0.0.1"},
		}},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer server.Close()
	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt)
	<-done
}
