package main

import (
	"fmt"
	"dogego/store"
)

func main() {
	t, c, err := store.ReadUtxoSnapshotTipAndCount(`C:\dogedata\mainnet\utxo.cache`)
	fmt.Println("tip", t, "count", c, "err", err)
	d, h, err := store.ReadUtxoSnapshotDiskMeta(`C:\dogedata\mainnet\utxo.cache`)
	fmt.Println("meta", d, h, err)
}
