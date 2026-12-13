package falcon

import "testing"

var benchSink byte

func benchKey1024(b *testing.B) (PublicKey, PrivateKey) {
	b.Helper()
	pub, priv, err := GenerateKey([]byte("go-falcon-bench-seed"))
	if err != nil {
		b.Fatal(err)
	}
	return pub, priv
}

func benchKey512(b *testing.B) (Det512PublicKey, Det512PrivateKey) {
	b.Helper()
	pub, priv, err := Det512GenerateKey([]byte("go-falcon-bench-seed"))
	if err != nil {
		b.Fatal(err)
	}
	return pub, priv
}

func BenchmarkGenerateKey1024(b *testing.B) {
	seed := []byte("go-falcon-bench-seed-000")
	for i := 0; i < b.N; i++ {
		seed[len(seed)-1] = byte(i)
		_, priv, err := GenerateKey(seed)
		if err != nil {
			b.Fatal(err)
		}
		benchSink ^= priv[1]
	}
}

func BenchmarkGenerateKey512(b *testing.B) {
	seed := []byte("go-falcon-bench-seed-000")
	for i := 0; i < b.N; i++ {
		seed[len(seed)-1] = byte(i)
		_, priv, err := Det512GenerateKey(seed)
		if err != nil {
			b.Fatal(err)
		}
		benchSink ^= priv[1]
	}
}

func BenchmarkSign1024(b *testing.B) {
	_, priv := benchKey1024(b)
	msg := []byte("benchmark message 0000")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		msg[len(msg)-1] = byte(i)
		sig, err := priv.SignCompressed(msg)
		if err != nil {
			b.Fatal(err)
		}
		benchSink ^= sig[2]
	}
}

func BenchmarkSign512(b *testing.B) {
	_, priv := benchKey512(b)
	msg := []byte("benchmark message 0000")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		msg[len(msg)-1] = byte(i)
		sig, err := priv.SignCompressed(msg)
		if err != nil {
			b.Fatal(err)
		}
		benchSink ^= sig[2]
	}
}

func BenchmarkVerify1024(b *testing.B) {
	pub, priv := benchKey1024(b)
	msg := []byte("benchmark message")
	sig, err := priv.SignCompressed(msg)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := pub.Verify(sig, msg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerify512(b *testing.B) {
	pub, priv := benchKey512(b)
	msg := []byte("benchmark message")
	sig, err := priv.SignCompressed(msg)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := pub.Verify(sig, msg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkConvertToCT1024(b *testing.B) {
	_, priv := benchKey1024(b)
	sig, err := priv.SignCompressed([]byte("benchmark message"))
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ct, err := sig.ConvertToCT()
		if err != nil {
			b.Fatal(err)
		}
		benchSink ^= ct[2]
	}
}
