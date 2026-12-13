// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"dogego/wire"
)

// scriptCheckWorkers is Core's -par default: one script-check thread per logical CPU.
// A single worker stays on the connect thread so a 1-core run does not pay for a queue.
func scriptCheckWorkers() int {
	n := runtime.GOMAXPROCS(0)
	if n < 1 {
		return 1
	}
	return n
}

// scriptCheckJob is one input, with the prevout script copied before the UTXO
// set moves on. Workers must not call PrevOutView: addTx runs on the connect
// thread while these jobs run.
type scriptCheckJob struct {
	batch   *scriptBatch
	txIndex uint32
	input   int
	tx      *wire.Tx
	pk      []byte
	flags   ScriptVerifyFlags
}

// scriptCheckQueue is the process-wide CCheckQueue. Workers stay up across
// blocks; each block gets its own scriptBatch and waits for that batch only.
type scriptCheckQueue struct {
	jobs chan scriptCheckJob
}

type scriptBatch struct {
	q      *scriptCheckQueue
	added  int
	left   atomic.Int32
	sealed atomic.Bool
	done   chan struct{}
	close  sync.Once

	mu    sync.Mutex
	err   error
	errTx uint32
	errIn int
}

var (
	sharedScriptOnce sync.Once
	sharedScripts    *scriptCheckQueue
)

func sharedScriptChecks(workers int) *scriptCheckQueue {
	sharedScriptOnce.Do(func() {
		sharedScripts = newScriptCheckQueue(workers)
	})
	return sharedScripts
}

func newScriptCheckQueue(workers int) *scriptCheckQueue {
	if workers < 2 {
		workers = 2
	}
	q := &scriptCheckQueue{
		jobs: make(chan scriptCheckJob, workers*32),
	}
	for i := 0; i < workers; i++ {
		go q.worker()
	}
	return q
}

func (q *scriptCheckQueue) begin() *scriptBatch {
	return &scriptBatch{q: q, done: make(chan struct{})}
}

func (q *scriptCheckQueue) worker() {
	for job := range q.jobs {
		q.runJob(job)
	}
}

func (q *scriptCheckQueue) runJob(job scriptCheckJob) {
	defer func() {
		if rec := recover(); rec != nil {
			job.batch.fail(job.txIndex, job.input, fmt.Errorf("script-verify: panic: %v", rec))
		}
		job.batch.complete()
	}()
	if err := checkInputDiscouragedOps(job.tx, job.input, job.pk, job.flags); err != nil {
		job.batch.fail(job.txIndex, job.input, err)
		return
	}
	if err := verifyInput(job.tx, job.input, job.pk, job.flags); err != nil {
		job.batch.fail(job.txIndex, job.input, err)
	}
}

// fail keeps the lowest tx index, then the lowest input index, so a parallel
// run reports the same input the serial walk would have failed first.
func (b *scriptBatch) fail(txIndex uint32, input int, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil && (txIndex > b.errTx || (txIndex == b.errTx && input >= b.errIn)) {
		return
	}
	b.err = fmt.Errorf("tx %d: input %d: %w", txIndex, input, err)
	b.errTx = txIndex
	b.errIn = input
}

func (b *scriptBatch) complete() {
	b.left.Add(-1)
	b.finishIfIdle()
}

// finishIfIdle closes the batch only after wait has sealed it and every
// enqueued job has finished. A fast input can hit zero before the next input
// of the same block is queued; closing there would panic on the real last job.
func (b *scriptBatch) finishIfIdle() {
	if b.sealed.Load() && b.left.Load() == 0 {
		b.close.Do(func() { close(b.done) })
	}
}

// enqueueTx snapshots every input script and hands the checks to the pool.
// Lookup failures stay on the connect thread, in input order.
func (b *scriptBatch) enqueueTx(txIndex uint32, tx *wire.Tx, view PrevOutView, flags ScriptVerifyFlags) error {
	if tx.HasWitness() {
		return ErrWitnessNotSupported
	}
	for i := range tx.Vin {
		prev, ok := view.Lookup(tx.Vin[i].PrevHash, tx.Vin[i].PrevIdx)
		if !ok {
			return fmt.Errorf("%w (input %d)", ErrMissingPrevout, i)
		}
		pk := append([]byte(nil), prev.PkScript...)
		b.added++
		b.left.Add(1)
		b.q.jobs <- scriptCheckJob{
			batch:   b,
			txIndex: txIndex,
			input:   i,
			tx:      tx,
			pk:      pk,
			flags:   flags,
		}
	}
	return nil
}

// wait blocks until every job enqueued on this batch has finished.
// Safe to call more than once. An empty batch returns immediately.
func (b *scriptBatch) wait() error {
	if b == nil || b.added == 0 {
		return nil
	}
	b.sealed.Store(true)
	b.finishIfIdle()
	<-b.done
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}
