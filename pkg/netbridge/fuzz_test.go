package netbridge

import "testing"

func FuzzParsePortSpec(f *testing.F) {
	f.Add("1=127.0.0.1:10001,peer=127.0.0.1:20001,speed=1000m")
	f.Add("2=:10002,speed=100h")
	f.Add("3=[::1]:5000,peer=[::1]:5001,speed=10m")
	f.Add("8=0.0.0.0:10008,speed=auto")
	f.Add("0=:1000")
	f.Add("-1=:1000")
	f.Add("1=")
	f.Add("1=badhost,peer=abc")
	f.Add("")

	f.Fuzz(func(t *testing.T, spec string) {
		ps, err := ParsePortSpec(spec)
		if err != nil {
			return
		}
		if ps.FrontPort < 1 || ps.BindAddr == "" {
			t.Fatalf("accepted invalid PortSpec %+v from %q", ps, spec)
		}
	})
}
