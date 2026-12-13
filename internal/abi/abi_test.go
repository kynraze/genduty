package abi

import "testing"

func TestTopicAndSelector(t *testing.T) {
	// Known values: the ERC-20 Transfer topic and the transfer(address,uint256) selector.
	if got := Topic("Transfer(address,address,uint256)"); got != "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef" {
		t.Fatalf("Topic = %s", got)
	}
	got := MustCall("transfer(address,uint256)", "0x00000000000000000000000000000000000000AA", uint64(5))
	want := "0xa9059cbb" + "00000000000000000000000000000000000000000000000000000000000000aa" +
		"0000000000000000000000000000000000000000000000000000000000000005"
	if got != want {
		t.Fatalf("Call = %s", got)
	}
	if _, err := Call("f(address)", "0x12"); err == nil {
		t.Fatal("short address accepted")
	}
}

func TestTupleString(t *testing.T) {
	// tuple(string a, string b) with a = "kynraze", b = "": the shape getIdentity returns.
	data := "0x" +
		"0000000000000000000000000000000000000000000000000000000000000020" + // tuple at 32
		"0000000000000000000000000000000000000000000000000000000000000040" + // a at tuple+64
		"0000000000000000000000000000000000000000000000000000000000000080" + // b at tuple+128
		"0000000000000000000000000000000000000000000000000000000000000007" +
		"6b796e72617a6500000000000000000000000000000000000000000000000000" +
		"0000000000000000000000000000000000000000000000000000000000000000"
	if got, err := TupleString(data, 0); err != nil || got != "kynraze" {
		t.Fatalf("field 0 = %q, %v", got, err)
	}
	if got, err := TupleString(data, 1); err != nil || got != "" {
		t.Fatalf("field 1 = %q, %v", got, err)
	}
	if _, err := TupleString("0x00", 0); err == nil {
		t.Fatal("short data accepted")
	}
}

func TestAddressArray(t *testing.T) {
	data := "0x" +
		"0000000000000000000000000000000000000000000000000000000000000020" +
		"0000000000000000000000000000000000000000000000000000000000000002" +
		"0000000000000000000000006d9e60f4851d0ce94f68ac2e3e5dab22b9c43b91" +
		"000000000000000000000000711d111510af2bb35c3929b709677a1e9f8ffce2"
	got, err := AddressArray(data)
	if err != nil || len(got) != 2 || got[0] != "0x6d9e60f4851d0ce94f68ac2e3e5dab22b9c43b91" || got[1] != "0x711d111510af2bb35c3929b709677a1e9f8ffce2" {
		t.Fatalf("AddressArray = %v, %v", got, err)
	}
	if _, err := AddressArray("0x" + "0000000000000000000000000000000000000000000000000000000000000020" + "0000000000000000000000000000000000000000000000000000000000000009"); err == nil {
		t.Fatal("truncated array accepted")
	}
	empty, err := AddressArray("0x" + "0000000000000000000000000000000000000000000000000000000000000020" + "0000000000000000000000000000000000000000000000000000000000000000")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty array = %v, %v", empty, err)
	}
}
