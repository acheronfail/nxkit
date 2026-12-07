package switchlink

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestDiscoveryIncludesServicePortHostnameAndAddress(t *testing.T) {
	service := newDiscoveryService("Desk", &net.TCPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 45001})
	query := dnsmessage.Message{
		Header: dnsmessage.Header{ID: 23},
		Questions: []dnsmessage.Question{{
			Name: dnsmessage.MustNewName("_NXKIT._tcp.local."), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET,
		}},
	}
	request, err := query.Pack()
	require.NoError(t, err)

	var response dnsmessage.Message
	require.NoError(t, response.Unpack(service.reply(request, true)))
	require.Equal(t, query.ID, response.ID)
	require.Equal(t, query.Questions, response.Questions)
	require.True(t, response.Response)
	require.True(t, response.Authoritative)
	require.Len(t, response.Answers, 1)
	require.Len(t, response.Additionals, 3)

	ptr := response.Answers[0].Body.(*dnsmessage.PTRResource)
	srv := response.Additionals[0].Body.(*dnsmessage.SRVResource)
	txt := response.Additionals[1].Body.(*dnsmessage.TXTResource)
	addr := response.Additionals[2]
	require.Equal(t, ptr.PTR, response.Additionals[0].Header.Name)
	require.Equal(t, ptr.PTR, response.Additionals[1].Header.Name)
	require.Equal(t, uint16(45001), srv.Port)
	require.Equal(t, []string{"version=1", "host=Desk"}, txt.TXT)
	require.Equal(t, srv.Target, addr.Header.Name)
	require.Equal(t, [4]byte{192, 0, 2, 10}, addr.Body.(*dnsmessage.AResource).A)
	require.Equal(t, uint32(10), addr.Header.TTL)
	require.Equal(t, dnsmessage.ClassINET, addr.Header.Class)

	query.Questions[0] = dnsmessage.Question{Name: srv.Target, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET | 0x8000}
	request, err = query.Pack()
	require.NoError(t, err)
	require.NoError(t, response.Unpack(service.reply(request, false)))
	require.Zero(t, response.ID)
	require.Empty(t, response.Questions)
	require.Len(t, response.Answers, 1)
	require.Empty(t, response.Additionals)
	require.Equal(t, dnsmessage.ClassINET|0x8000, response.Answers[0].Header.Class)
}

func TestDiscoveryIgnoresUnrelatedOrMalformedQueries(t *testing.T) {
	service := newDiscoveryService("Desk", &net.TCPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 45001})
	query := dnsmessage.Message{Questions: []dnsmessage.Question{{
		Name: dnsmessage.MustNewName("_unrelated._tcp.local."), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET,
	}}}
	request, err := query.Pack()
	require.NoError(t, err)
	require.Empty(t, service.reply(request, true))
	require.Empty(t, service.reply(request[:14], true))
}
