package bindgen

import "testing"

func TestSnakeCase(t *testing.T) {
	for in, want := range map[string]string{
		"HTTPClient": "http_client", "DERControlR2_3": "der_control_r2_3", "UnitID": "unit_id",
		"GroupIPv4": "group_ipv4", "IPv6Addr": "ipv6_addr", "LFDI": "lfdi", "SFDIType": "sfdi_type",
		"MarshalXML": "marshal_xml", "X509KeyPair": "x509_key_pair", "NewHTTPClient": "new_http_client",
		"Type": "type", "mRID": "m_rid",
	} {
		if got := snakeCase(in); got != want {
			t.Errorf("snakeCase(%q) = %q, want %q", in, got, want)
		}
	}
	if got := rustIdent("Type"); got != "type_" {
		t.Errorf("rustIdent(Type) = %q", got)
	}
}
