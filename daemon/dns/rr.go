package dns

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/miekg/dns"

	"github.com/opensvc/om3/v3/util/dnsname"
)

// The records are built field by field, never parsed from a text: a name
// holding a space, a semicolon or a zone file directive, as a hostname of a
// container may, then can not carry another record, nor make the daemon read
// a file. A record whose names are not plain labels is not published at all.

// checkRecord says whether the names of the record, its own and the one its
// content names, are plain labels.
func checkRecord(record Record) error {
	if err := dnsname.CheckName(record.Name); err != nil {
		return err
	}
	switch record.Type {
	case "PTR", "NS", "CNAME":
		return dnsname.CheckName(record.Content)
	case "SRV":
		fields := strings.Fields(record.Content)
		if len(fields) != 4 {
			return fmt.Errorf("SRV content %q: not <priority> <weight> <port> <target>", record.Content)
		}
		return dnsname.CheckName(fields[3])
	}
	return nil
}

// rrOf returns the record in wire form, its fields read from the record, the
// serial of a SOA replaced by serial.
func rrOf(record Record, serial uint32) (dns.RR, error) {
	if err := checkRecord(record); err != nil {
		return nil, err
	}
	hdr := func(rrtype uint16) dns.RR_Header {
		return dns.RR_Header{
			Name:   dns.Fqdn(record.Name),
			Rrtype: rrtype,
			Class:  dns.ClassINET,
			Ttl:    uint32(record.TTL),
		}
	}
	switch record.Type {
	case "A":
		ip := net.ParseIP(record.Content).To4()
		if ip == nil {
			return nil, fmt.Errorf("A content %q: not an IPv4 address", record.Content)
		}
		return &dns.A{Hdr: hdr(dns.TypeA), A: ip}, nil
	case "AAAA":
		ip := net.ParseIP(record.Content)
		if ip == nil || ip.To4() != nil {
			return nil, fmt.Errorf("AAAA content %q: not an IPv6 address", record.Content)
		}
		return &dns.AAAA{Hdr: hdr(dns.TypeAAAA), AAAA: ip}, nil
	case "PTR":
		return &dns.PTR{Hdr: hdr(dns.TypePTR), Ptr: dns.Fqdn(record.Content)}, nil
	case "NS":
		return &dns.NS{Hdr: hdr(dns.TypeNS), Ns: dns.Fqdn(record.Content)}, nil
	case "CNAME":
		return &dns.CNAME{Hdr: hdr(dns.TypeCNAME), Target: dns.Fqdn(record.Content)}, nil
	case "SRV":
		fields := strings.Fields(record.Content)
		var n [3]uint16
		for i := range n {
			v, err := strconv.ParseUint(fields[i], 10, 16)
			if err != nil {
				return nil, fmt.Errorf("SRV content %q: %w", record.Content, err)
			}
			n[i] = uint16(v)
		}
		return &dns.SRV{Hdr: hdr(dns.TypeSRV), Priority: n[0], Weight: n[1], Port: n[2], Target: dns.Fqdn(fields[3])}, nil
	case "SOA":
		fields := strings.Fields(record.Content)
		if len(fields) != 7 {
			return nil, fmt.Errorf("SOA content %q: not 7 fields", record.Content)
		}
		if err := dnsname.CheckName(fields[0]); err != nil {
			return nil, fmt.Errorf("SOA content %q: %w", record.Content, err)
		}
		// The mailbox comes from cluster.dns_contact, its local part
		// free to hold an escaped dot or a plus: a field of the record,
		// never parsed, it has only to encode.
		if _, ok := dns.IsDomainName(fields[1]); !ok {
			return nil, fmt.Errorf("SOA content %q: mailbox %q is not a domain name", record.Content, fields[1])
		}
		var n [4]uint32
		for i := range n {
			v, err := strconv.ParseUint(fields[3+i], 10, 32)
			if err != nil {
				return nil, fmt.Errorf("SOA content %q: %w", record.Content, err)
			}
			n[i] = uint32(v)
		}
		return &dns.SOA{
			Hdr:     hdr(dns.TypeSOA),
			Ns:      dns.Fqdn(fields[0]),
			Mbox:    dns.Fqdn(fields[1]),
			Serial:  serial,
			Refresh: n[0],
			Retry:   n[1],
			Expire:  n[2],
			Minttl:  n[3],
		}, nil
	}
	return nil, fmt.Errorf("record type %s not published", record.Type)
}

// warnInvalidRecord says, once per name, a record of an instance not
// published, its names not plain labels.
func (t *Manager) warnInvalidRecord(p fmt.Stringer, node string, record Record, err error) {
	if t.invalidNames == nil {
		t.invalidNames = make(map[string]struct{})
	}
	k := p.String() + "@" + node + " " + record.Type + " " + record.Name
	if _, ok := t.invalidNames[k]; ok {
		return
	}
	if len(t.invalidNames) > 1000 {
		t.invalidNames = make(map[string]struct{})
	}
	t.invalidNames[k] = struct{}{}
	t.log.Warnf("%s@%s: do not publish the record %s %q: %s", p, node, record.Type, record.Name, err)
}
