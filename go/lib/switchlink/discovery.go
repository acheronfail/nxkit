package switchlink

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

const mdnsPort = 5353

var (
	mdnsGroup   = net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: mdnsPort}
	serviceType = dnsmessage.MustNewName("_nxkit._tcp.local.")
)

type discoveryService struct {
	name    string
	records []dnsmessage.Resource
}

func computerName() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	name = strings.Trim(strings.Map(func(r rune) rune {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9', r == '-':
			return r
		default:
			return '-'
		}
	}, name), "-")
	if name == "" {
		return "NXKit"
	}
	return strings.TrimRight(name[:min(len(name), 28)], "-")
}

func newDiscoveryService(name string, addr *net.TCPAddr) discoveryService {
	address := strings.ReplaceAll(addr.IP.String(), ".", "-")
	instance := dnsmessage.MustNewName(fmt.Sprintf("%s-%s-%d.%s", name, address, addr.Port, serviceType))
	host := dnsmessage.MustNewName(fmt.Sprintf("nxkit-%s-%s.local.", strings.ToLower(name), address))
	record := func(owner dnsmessage.Name, body dnsmessage.ResourceBody) dnsmessage.Resource {
		return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: owner, Class: dnsmessage.ClassINET}, Body: body}
	}
	return discoveryService{name: name, records: []dnsmessage.Resource{
		record(serviceType, &dnsmessage.PTRResource{PTR: instance}),
		record(instance, &dnsmessage.SRVResource{Port: uint16(addr.Port), Target: host}),
		record(instance, &dnsmessage.TXTResource{TXT: []string{"version=" + protocol, "host=" + name}}),
		record(host, &dnsmessage.AResource{A: [4]byte(addr.IP.To4())}),
	}}
}

func (service discoveryService) reply(packet []byte, legacy bool) []byte {
	var query dnsmessage.Message
	if len(packet) < 12 || packet[4] != 0 || packet[5] > 16 || query.Unpack(packet) != nil ||
		query.Response || query.OpCode != 0 || query.Truncated {
		return nil
	}
	var answers [4]bool
	for _, question := range query.Questions {
		if question.Class&0x7fff != dnsmessage.ClassINET {
			continue
		}
		for i, record := range service.records {
			if strings.EqualFold(record.Header.Name.String(), question.Name.String()) &&
				matchesDiscoveryType(question.Type, i) {
				answers[i] = true
			}
		}
	}

	response := dnsmessage.Message{Header: dnsmessage.Header{Response: true, Authoritative: true}}
	if legacy {
		response.ID, response.Questions = query.ID, query.Questions
	}
	for i, record := range service.records {
		if legacy {
			record.Header.TTL = 10
		} else {
			record.Header.TTL = 30
			if i != 0 {
				record.Header.Class |= 0x8000
			}
		}
		if answers[i] {
			response.Answers = append(response.Answers, record)
		} else if answers[0] || (answers[1] && i == 3) {
			response.Additionals = append(response.Additionals, record)
		}
	}
	if len(response.Answers) == 0 {
		return nil
	}
	reply, err := response.Pack()
	if err != nil {
		return nil
	}
	return reply
}

func matchesDiscoveryType(question dnsmessage.Type, index int) bool {
	types := [...]dnsmessage.Type{dnsmessage.TypePTR, dnsmessage.TypeSRV, dnsmessage.TypeTXT, dnsmessage.TypeA}
	return question == dnsmessage.TypeALL || question == types[index]
}

type mdnsResponder struct {
	conn *net.UDPConn
}

func startDiscovery(addr *net.TCPAddr) (*mdnsResponder, string, error) {
	iface, subnet, err := discoveryInterface(addr.IP)
	if err != nil {
		return nil, "", err
	}
	service := newDiscoveryService(computerName(), addr)
	conn, err := net.ListenMulticastUDP("udp4", iface, &mdnsGroup)
	if err != nil {
		return nil, "", err
	}
	multicast := ipv4.NewPacketConn(conn)
	if err := multicast.SetMulticastLoopback(true); err != nil {
		conn.Close()
		return nil, "", err
	}
	multicast.SetTTL(255)
	multicast.SetMulticastTTL(255)
	responder := &mdnsResponder{conn: conn}
	go responder.serve(service, subnet)
	return responder, service.name, nil
}

func discoveryInterface(ip net.IP) (*net.Interface, *net.IPNet, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, nil, err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			host, subnet, err := net.ParseCIDR(address.String())
			if err == nil && ip.Equal(host) {
				return &iface, subnet, nil
			}
		}
	}
	return nil, nil, errors.New("the selected network interface does not support multicast")
}

func (r *mdnsResponder) serve(service discoveryService, subnet *net.IPNet) {
	var packet [1500]byte
	for {
		length, peer, err := r.conn.ReadFromUDP(packet[:])
		if err != nil {
			return
		}
		if !peer.IP.IsGlobalUnicast() || !subnet.Contains(peer.IP) {
			continue
		}
		legacy := peer.Port != mdnsPort
		reply := service.reply(packet[:length], legacy)
		if len(reply) != 0 {
			if !legacy {
				peer = &mdnsGroup
			}
			r.conn.SetWriteDeadline(time.Now().Add(time.Second))
			r.conn.WriteToUDP(reply, peer)
		}
	}
}
