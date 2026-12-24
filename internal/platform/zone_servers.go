package platform

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// ZoneServers is what the zone's own name servers answer (qits-4838): the port of
// qits-bootstrap-cli's ZoneServers. A resolver keeps "no such name" for up to an hour, so a wait
// for a new record asks the servers that hold the zone, which keep nothing.
//
// One question over UDP, written out. The JDK's DNS provider is JNDI, which finds its classes by
// name: the native binary may lack them, and only a real run would show it. (The Go port keeps
// the hand-written question for the same reason it was written: it asks exactly the server named
// and nothing in between, which net.Resolver does not promise.)
type ZoneServers struct {
	// ResolvConf is this container's own resolv.conf — PrivateEdgeResolvers.ownResolvConf in the
	// Java CLI, which is not ported here.
	ResolvConf func() (string, error)
}

const (
	zoneServersPort       = 53
	zoneServersTypeA      = 1
	zoneServersTypeNS     = 2
	zoneServersNoSuchName = 3
	zoneServersTries      = 3
	zoneServersTimeout    = 2000 * time.Millisecond
)

// Addresses is the IPv4 addresses each name server of zone answers for name, by server.
func (z ZoneServers) Addresses(ctx context.Context, zone, name string) (map[string][]string, error) {
	resolver, err := z.ownResolver()
	if err != nil {
		return nil, err
	}
	servers, err := zoneServersAsk(ctx, net.JoinHostPort(resolver, strconv.Itoa(zoneServersPort)), zone, zoneServersTypeNS)
	if err != nil {
		return nil, err
	}
	answers := map[string][]string{}
	for _, server := range servers {
		ips, err := net.DefaultResolver.LookupHost(ctx, server)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%s resolves to no address", server)
		}
		addresses, err := ZoneServerAddresses(ctx, net.JoinHostPort(ips[0], strconv.Itoa(zoneServersPort)), name)
		if err != nil {
			return nil, err
		}
		answers[server] = addresses
	}
	return answers, nil
}

// ZoneServerAddresses is the IPv4 addresses one server (host:port) answers, none when it says
// there is no such name.
func ZoneServerAddresses(ctx context.Context, server, name string) ([]string, error) {
	return zoneServersAsk(ctx, server, name, zoneServersTypeA)
}

// ownResolver is this container's own resolver, which finds the zone's servers.
func (z ZoneServers) ownResolver() (string, error) {
	conf, err := z.ResolvConf()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(conf, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			return fields[1], nil
		}
	}
	return "", errors.New("no nameserver in this container's resolv.conf")
}

func zoneServersAsk(ctx context.Context, server, name string, recordType int) ([]string, error) {
	var idBytes [2]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return nil, err
	}
	id := binary.BigEndian.Uint16(idBytes[:])
	question := zoneServersQuestion(id, name, recordType)
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	buffer := make([]byte, 4096)
	for tries := 0; tries < zoneServersTries; tries++ {
		if _, err := conn.Write(question); err != nil {
			return nil, err
		}
		deadline := time.Now().Add(zoneServersTimeout)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		if err := conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
		var packet []byte
		for {
			n, err := conn.Read(buffer)
			if err != nil {
				var timeout net.Error
				if errors.As(err, &timeout) && timeout.Timeout() {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					break
				}
				return nil, err
			}
			if n >= 12 && binary.BigEndian.Uint16(buffer[0:2]) == id {
				packet = append([]byte(nil), buffer[:n]...)
				break
			}
		}
		if packet == nil {
			continue
		}
		values, err := zoneServersRecords(packet, recordType)
		var broken zoneServersBroken
		if errors.As(err, &broken) {
			return nil, fmt.Errorf("%s answered %s unreadably: %w", server, name, err)
		}
		return values, err
	}
	return nil, fmt.Errorf("%s did not answer for %s", server, name)
}

func zoneServersQuestion(id uint16, name string, recordType int) []byte {
	out := binary.BigEndian.AppendUint16(nil, id)
	out = binary.BigEndian.AppendUint16(out, 0x0100) // Recursion, for the own resolver; a zone's server ignores it.
	out = binary.BigEndian.AppendUint16(out, 1)
	out = append(out, make([]byte, 6)...)
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		out = append(out, byte(len(label)))
		out = append(out, label...)
	}
	out = append(out, 0)
	out = binary.BigEndian.AppendUint16(out, uint16(recordType))
	return binary.BigEndian.AppendUint16(out, 1)
}

// zoneServersBroken is an answer that does not parse: it runs past its end, or a name points
// forward.
type zoneServersBroken struct{ reason string }

func (b zoneServersBroken) Error() string { return b.reason }

// zoneServersReader is a cursor over one answer that fails rather than reading past it.
type zoneServersReader struct {
	data []byte
	at   int
}

func (r *zoneServersReader) take(n int) ([]byte, error) {
	if n < 0 || r.at+n > len(r.data) {
		return nil, zoneServersBroken{"the answer ends early"}
	}
	b := r.data[r.at : r.at+n]
	r.at += n
	return b, nil
}

func (r *zoneServersReader) u16() (int, error) {
	b, err := r.take(2)
	if err != nil {
		return 0, err
	}
	return int(binary.BigEndian.Uint16(b)), nil
}

func zoneServersRecords(answer []byte, recordType int) ([]string, error) {
	r := &zoneServersReader{data: answer}
	if len(answer) < 12 {
		return nil, zoneServersBroken{"the answer ends early"}
	}
	flags := int(binary.BigEndian.Uint16(answer[2:4]))
	code := flags & 0xF
	if code == zoneServersNoSuchName {
		return []string{}, nil
	}
	if code != 0 || flags&0x0200 != 0 {
		if code != 0 {
			return nil, fmt.Errorf("the name server answered error %d", code)
		}
		return nil, errors.New("the name server answered with more than one packet holds")
	}
	questions := int(int16(binary.BigEndian.Uint16(answer[4:6])))
	count := int(int16(binary.BigEndian.Uint16(answer[6:8])))
	r.at = 12
	for i := 0; i < questions; i++ {
		if _, err := zoneServersName(r); err != nil {
			return nil, err
		}
		if _, err := r.take(4); err != nil {
			return nil, err
		}
	}
	values := []string{}
	for i := 0; i < count; i++ {
		if _, err := zoneServersName(r); err != nil {
			return nil, err
		}
		found, err := r.u16()
		if err != nil {
			return nil, err
		}
		if _, err := r.take(6); err != nil { // class and TTL
			return nil, err
		}
		length, err := r.u16()
		if err != nil {
			return nil, err
		}
		end := r.at + length
		if found == recordType && recordType == zoneServersTypeNS {
			name, err := zoneServersName(r)
			if err != nil {
				return nil, err
			}
			values = append(values, name)
		} else if found == recordType {
			address, err := r.take(4)
			if err != nil {
				return nil, err
			}
			values = append(values, net.IP(address).String())
		}
		r.at = end
	}
	return values, nil
}

// zoneServersName reads a name and leaves r behind it. A pointer only ever leads backwards.
func zoneServersName(at *zoneServersReader) (string, error) {
	var labels []string
	read := at
	for {
		b, err := read.take(1)
		if err != nil {
			return "", err
		}
		length := int(b[0])
		if length == 0 {
			break
		}
		if length >= 0xC0 {
			here := read.at - 1
			low, err := read.take(1)
			if err != nil {
				return "", err
			}
			target := (length&0x3F)<<8 | int(low[0])
			if target >= here {
				return "", zoneServersBroken{"a name points forward"}
			}
			read = &zoneServersReader{data: read.data, at: target}
			continue
		}
		label, err := read.take(length)
		if err != nil {
			return "", err
		}
		labels = append(labels, string(label))
	}
	return strings.Join(labels, "."), nil
}
