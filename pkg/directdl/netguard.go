package directdl

// Protección contra SSRF. La API de tgdown se puede usar en remoto con token
// (y por Tailscale), así que «descarga esta URL» no puede servir para que la
// app haga peticiones a la red local o al propio equipo: routers, paneles de
// administración, el propio servidor de tgdown, metadatos de nube…
//
// La comprobación va en el Control del dialer, que recibe la IP YA RESUELTA
// justo antes de conectar. Así cubre también las redirecciones (cada salto
// abre su propia conexión) y el «DNS rebinding» (un nombre que primero
// resuelve a una IP pública y luego a 127.0.0.1).

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

// ErrBlockedAddress: el destino es una dirección local o privada.
var ErrBlockedAddress = errors.New("destination address is local or private")

// cgnat es 100.64.0.0/10: la usa Tailscale para los equipos de la red privada.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// blockedIP informa si una IP no es un destino público de Internet.
func blockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsValid() ||
		ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		cgnat.Contains(ip)
}

// guardControl es el Control del net.Dialer: rechaza la conexión si la IP de
// destino no es pública.
func guardControl(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || blockedIP(ip) {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, host)
	}
	return nil
}
