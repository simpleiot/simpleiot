package modbus

import (
	"bytes"
	"io"
	"testing"
	"time"
)

func readFrame(t *testing.T, p *VirtualPort) []byte {
	t.Helper()

	got := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 64)
		n, err := p.Read(buf)
		if err != nil {
			got <- nil
			return
		}
		got <- buf[:n]
	}()

	select {
	case f := <-got:
		return f
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for frame")
		return nil
	}
}

func TestVirtualPort(t *testing.T) {
	port := VirtualPortPrefix + t.Name()

	client, err := OpenVirtualPort(port, TransportClient, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if _, err := OpenVirtualPort(port, TransportClient, time.Second); err == nil {
		t.Fatal("a second client attached to the bus")
	}

	s1, err := OpenVirtualPort(port, TransportServer, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()

	s2, err := OpenVirtualPort(port, TransportServer, 0)
	if err != nil {
		t.Fatal(err)
	}

	req := []byte{1, 2, 3}
	if _, err := client.Write(req); err != nil {
		t.Fatal(err)
	}

	for _, s := range []*VirtualPort{s1, s2} {
		if f := readFrame(t, s); !bytes.Equal(f, req) {
			t.Fatalf("server got %v, expected %v", f, req)
		}
	}

	resp := []byte{4, 5}
	if _, err := s2.Write(resp); err != nil {
		t.Fatal(err)
	}

	if f := readFrame(t, client); !bytes.Equal(f, resp) {
		t.Fatalf("client got %v, expected %v", f, resp)
	}

	// a closed port releases its reader and leaves the bus
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := s2.Read(make([]byte, 8)); n != 0 || err != io.EOF {
		t.Fatalf("read on closed port returned %v, %v", n, err)
	}
	if _, err := s2.Write(resp); err == nil {
		t.Fatal("write on closed port succeeded")
	}
}

func TestVirtualBusRtu(t *testing.T) {
	port := VirtualPortPrefix + t.Name()

	for _, id := range []byte{1, 2} {
		p, err := OpenVirtualPort(port, TransportServer, 0)
		if err != nil {
			t.Fatal(err)
		}
		regs := &Regs{}
		regs.AddReg(10, 1)
		if err := regs.WriteReg(10, uint16(id)*100); err != nil {
			t.Fatal(err)
		}
		s := NewServer(id, NewRTU(p), regs, 0)
		go s.Listen(func(error) {}, func() {}, func() {})
		defer s.Close()
	}

	p, err := OpenVirtualPort(port, TransportClient, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(NewRTU(p), 0)
	defer c.Close()

	for _, id := range []byte{1, 2} {
		regs, err := c.ReadHoldingRegs(id, 10, 1)
		if err != nil {
			t.Fatalf("read from server %v: %v", id, err)
		}
		if regs[0] != uint16(id)*100 {
			t.Fatalf("server %v returned %v", id, regs[0])
		}
	}
	// no device answers for an ID that is not on the bus
	if _, err := c.ReadHoldingRegs(9, 10, 1); err == nil {
		t.Fatal("read from a missing device succeeded")
	}
}
