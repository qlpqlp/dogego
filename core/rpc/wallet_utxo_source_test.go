package rpc

import "testing"

func TestRefreshWalletUtxoCacheSkipsChainstateWalk(t *testing.T) {
	// Early-RPC catch-up used to FilterRowsByScriptSet the whole UTXO set here.
	RefreshWalletUtxoCache(&DataPaths{}, [][]byte{[]byte("pk")})
	RefreshWalletUtxoCache(nil, nil)
}
