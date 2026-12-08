package udpserver

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	domainMatcher "mdtt/internal/domainmatcher"
	Enums "mdtt/internal/enums"
)

func TestDNSOverTCPHandlesMultipleRequests(t *testing.T) {
	server := &Server{domainMatcher: domainMatcher.New([]string{"vpn.example.com"}, 3)}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := server.startDNSTCP(ctx, listener)
	defer func() { cancel(); <-done }()
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint16{0x4242, 0x5151} {
		query := buildTestDNSQuery(id, "example.org", Enums.DNS_RECORD_TYPE_A)
		packet := binary.BigEndian.AppendUint16(nil, uint16(len(query)))
		if _, err := client.Write(append(packet, query...)); err != nil {
			t.Fatal(err)
		}
		var length [2]byte
		if _, err := io.ReadFull(client, length[:]); err != nil {
			t.Fatal(err)
		}
		response := make([]byte, binary.BigEndian.Uint16(length[:]))
		if _, err := io.ReadFull(client, response); err != nil {
			t.Fatal(err)
		}
		if len(response) < 12 || binary.BigEndian.Uint16(response[:2]) != id ||
			response[3]&0x0F != Enums.DNSR_CODE_NAME_ERROR {
			t.Fatalf("unexpected DNS response: %x", response)
		}
	}
}

func TestHandlePacketRejectsUnauthorizedDomainAsNXDOMAIN(t *testing.T) {
	server := &Server{
		domainMatcher: domainMatcher.New([]string{"vpn.example.com"}, 3),
	}
	request := buildTestDNSQuery(0x4242, "example.org", Enums.DNS_RECORD_TYPE_A)

	response := server.handlePacket(request)
	if response == nil {
		t.Fatal("expected DNS response, got nil")
	}

	flags := binary.BigEndian.Uint16(response[2:4])
	if got := flags & 0x000F; got != Enums.DNSR_CODE_NAME_ERROR {
		t.Fatalf("unexpected rcode: got=%d want=%d", got, Enums.DNSR_CODE_NAME_ERROR)
	}
	if flags&(1<<7) != 0 {
		t.Fatal("unauthorized-domain response must clear RA")
	}
	if flags&(1<<10) == 0 {
		t.Fatal("unauthorized-domain response must set AA")
	}
	if flags&(1<<8) == 0 {
		t.Fatal("unauthorized-domain response must preserve RD")
	}
	if got := binary.BigEndian.Uint16(response[4:6]); got != 1 {
		t.Fatalf("unexpected qdcount: got=%d want=1", got)
	}
	if got := binary.BigEndian.Uint16(response[6:8]); got != 0 {
		t.Fatalf("unexpected ancount: got=%d want=0", got)
	}
}

func TestHandlePacketRejectsMatcherFormatErrorAsFORMERR(t *testing.T) {
	server := &Server{
		domainMatcher: domainMatcher.New([]string{"vpn.example.com"}, 3),
	}
	request := buildTestDNSQuery(0x5151, ".", Enums.DNS_RECORD_TYPE_TXT)

	response := server.handlePacket(request)
	if response == nil {
		t.Fatal("expected DNS response, got nil")
	}

	flags := binary.BigEndian.Uint16(response[2:4])
	if got := flags & 0x000F; got != Enums.DNSR_CODE_FORMAT_ERROR {
		t.Fatalf("unexpected rcode: got=%d want=%d", got, Enums.DNSR_CODE_FORMAT_ERROR)
	}
}

func TestHandlePacketKeepsUnsupportedAllowedAQueryAsNoData(t *testing.T) {
	server := &Server{
		domainMatcher: domainMatcher.New([]string{"vpn.example.com"}, 3),
	}
	request := buildTestDNSQuery(0x6161, "probe.vpn.example.com", Enums.DNS_RECORD_TYPE_A)

	response := server.handlePacket(request)
	if response == nil {
		t.Fatal("expected DNS response, got nil")
	}

	flags := binary.BigEndian.Uint16(response[2:4])
	if got := flags & 0x000F; got != Enums.DNSR_CODE_NO_ERROR {
		t.Fatalf("unexpected rcode: got=%d want=%d", got, Enums.DNSR_CODE_NO_ERROR)
	}
	if got := binary.BigEndian.Uint16(response[6:8]); got != 0 {
		t.Fatalf("unexpected ancount: got=%d want=0", got)
	}
}

func TestSafeHandlePacketPreservesRequestParsingWithoutFallback(t *testing.T) {
	server := &Server{
		domainMatcher: domainMatcher.New([]string{"vpn.example.com"}, 3),
	}
	request := append(buildTestDNSQuery(0x6262, "example.org", Enums.DNS_RECORD_TYPE_A), 0)

	response := server.safeHandlePacket(request)
	if response == nil {
		t.Fatal("expected DNS response for request with trailing data, got nil")
	}

	flags := binary.BigEndian.Uint16(response[2:4])
	if got := flags & 0x000F; got != Enums.DNSR_CODE_NAME_ERROR {
		t.Fatalf("unexpected rcode: got=%d want=%d", got, Enums.DNSR_CODE_NAME_ERROR)
	}
}

func TestHandlePacketDropsNonRequestDatagrams(t *testing.T) {
	server := &Server{}
	response := buildTestDNSQuery(0x6262, "example.org", Enums.DNS_RECORD_TYPE_A)
	response[2] |= 0x80

	incompleteQuestions := buildTestDNSQuery(0x6363, "example.org", Enums.DNS_RECORD_TYPE_A)
	binary.BigEndian.PutUint16(incompleteQuestions[4:6], 2)

	emptyQuestion := make([]byte, 12)

	for name, packet := range map[string][]byte{
		"response":             response,
		"incomplete questions": incompleteQuestions,
		"empty question":       emptyQuestion,
	} {
		t.Run(name, func(t *testing.T) {
			if reply := server.handlePacket(packet); reply != nil {
				t.Fatalf("non-request datagram received a reply: %x", reply)
			}
		})
	}
}

func buildTestDNSQuery(id uint16, name string, qtype uint16) []byte {
	qname := encodeTestDNSName(name)
	packet := make([]byte, 12+len(qname)+4)
	binary.BigEndian.PutUint16(packet[0:2], id)
	binary.BigEndian.PutUint16(packet[2:4], 0x0100)
	binary.BigEndian.PutUint16(packet[4:6], 1)

	offset := 12
	offset += copy(packet[offset:], qname)
	binary.BigEndian.PutUint16(packet[offset:offset+2], qtype)
	binary.BigEndian.PutUint16(packet[offset+2:offset+4], Enums.DNSQ_CLASS_IN)
	return packet
}

func encodeTestDNSName(name string) []byte {
	if name == "." || name == "" {
		return []byte{0}
	}

	encoded := make([]byte, 0, len(name)+2)
	labelStart := 0
	for i := 0; i <= len(name); i++ {
		if i != len(name) && name[i] != '.' {
			continue
		}

		labelLen := i - labelStart
		encoded = append(encoded, byte(labelLen))
		encoded = append(encoded, name[labelStart:i]...)
		labelStart = i + 1
	}
	return append(encoded, 0)
}
