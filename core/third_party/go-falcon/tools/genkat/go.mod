module github.com/nullun/go-falcon/tools/genkat

go 1.24

require (
	github.com/algorand/falcon v0.0.0
	github.com/nullun/go-falcon v0.0.0
)

require (
	golang.org/x/crypto v0.33.0 // indirect
	golang.org/x/sys v0.30.0 // indirect
)

// The KAT generator runs the reference C implementation directly, from
// the pinned submodule (git submodule update --init).
replace github.com/algorand/falcon => ./reference/falcon

replace github.com/nullun/go-falcon => ../..
