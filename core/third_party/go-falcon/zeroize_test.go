package falcon

import "testing"

func TestZeroize(t *testing.T) {
	_, sk, err := GenerateKey([]byte("zeroize test seed"))
	if err != nil {
		t.Fatal(err)
	}
	if sk == (PrivateKey{}) {
		t.Fatal("generated key is all zero")
	}
	sk.Zeroize()
	if sk != (PrivateKey{}) {
		t.Fatal("Zeroize left nonzero bytes")
	}
	((*PrivateKey)(nil)).Zeroize() // must not panic

	_, sk512, err := Det512GenerateKey([]byte("zeroize test seed"))
	if err != nil {
		t.Fatal(err)
	}
	if sk512 == (Det512PrivateKey{}) {
		t.Fatal("generated det512 key is all zero")
	}
	sk512.Zeroize()
	if sk512 != (Det512PrivateKey{}) {
		t.Fatal("Zeroize left nonzero bytes")
	}
	((*Det512PrivateKey)(nil)).Zeroize()
}
