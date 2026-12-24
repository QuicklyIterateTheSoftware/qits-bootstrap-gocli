package platform

import (
	"context"
	"encoding/binary"
	"net"
	"reflect"
	"testing"
)

// One question to one name server, against a server of the test's own.
func TestZoneServersTheAddressIsReadAndAMissingNameIsEmpty(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { zoneServersServe(conn); close(done) }()
	address := conn.LocalAddr().String()
	ctx := context.Background()

	got, err := ZoneServerAddresses(ctx, address, "idp.qits.example.test")
	if err != nil || !reflect.DeepEqual(got, []string{"10.231.8.206"}) {
		t.Fatalf("idp = %v, %v", got, err)
	}
	got, err = ZoneServerAddresses(ctx, address, "none.qits.example.test")
	if err != nil || len(got) != 0 {
		t.Fatalf("none = %v, %v", got, err)
	}
	conn.Close()
	<-done
}

// zoneServersServe answers a name that begins with idp with one address, and any other with
// NXDOMAIN.
func zoneServersServe(conn net.PacketConn) {
	buffer := make([]byte, 512)
	for {
		n, from, err := conn.ReadFrom(buffer)
		if err != nil {
			// The test is over.
			return
		}
		asked := append([]byte(nil), buffer[:n]...)
		known := asked[13] == 'i'
		end := 12
		for asked[end] != 0 {
			end += int(asked[end]) + 1
		}
		answer := append([]byte(nil), asked[:end+5]...)
		flags, count := uint16(0x8403), uint16(0)
		if known {
			flags, count = 0x8400, 1
		}
		binary.BigEndian.PutUint16(answer[2:], flags)
		binary.BigEndian.PutUint16(answer[6:], count)
		binary.BigEndian.PutUint16(answer[8:], 0)
		binary.BigEndian.PutUint16(answer[10:], 0)
		if known {
			answer = binary.BigEndian.AppendUint16(answer, 0xC00C)
			answer = binary.BigEndian.AppendUint16(answer, 1)
			answer = binary.BigEndian.AppendUint16(answer, 1)
			answer = binary.BigEndian.AppendUint32(answer, 60)
			answer = binary.BigEndian.AppendUint16(answer, 4)
			answer = append(answer, 10, 231, 8, 206)
		}
		if _, err := conn.WriteTo(answer, from); err != nil {
			return
		}
	}
}
