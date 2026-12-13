package falcon

import (
	"bufio"
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fprCTFuncs lists every function of the FPEMU engine; each must
// compile to code with zero conditional branches (the fixed-trip-count
// loops of the C reference are fully unrolled in the Go port, so not
// even a public loop back-edge is permitted).
//
// Taking each function's value here also forces the linker to keep a
// standalone copy of it in the test binary, so TestFprBranchless can
// disassemble it even when every call site is inlined. Inlined copies
// are not individually inspected, but the function bodies contain no
// comparison or boolean operation on data, so inlining has no branch
// to reintroduce.
var fprCTFuncs = map[string]any{
	"fprURsh":         fprURsh,
	"fprIRsh":         fprIRsh,
	"fprULsh":         fprULsh,
	"fprNorm64":       fprNorm64,
	"fprNorm64Ladder": fprNorm64Ladder,
	"fprMk":           fprMk,
	"fprScaled":       fprScaled,
	"fprOf":           fprOf,
	"fprRint":         fprRint,
	"fprFloor":        fprFloor,
	"fprTrunc":        fprTrunc,
	"fprAdd":          fprAdd,
	"fprSub":          fprSub,
	"fprNeg":          fprNeg,
	"fprHalf":         fprHalf,
	"fprDouble":       fprDouble,
	"fprMul":          fprMul,
	"fprMulTop":       fprMulTop,
	"fprSqr":          fprSqr,
	"fprDiv":          fprDiv,
	"fprInvOp":        fprInvOp,
	"fprDivStep":      fprDivStep,
	"fprSqrt":         fprSqrt,
	"fprSqrtStep":     fprSqrtStep,
	"fprLt":           fprLt,
	"fprExpmP63":      fprExpmP63,
}

// arm64 conditional branch mnemonics as printed by go tool objdump.
// Unconditional branches print as JMP and calls as CALL, so anything
// in this set is a genuine conditional.
var arm64CondBranches = map[string]bool{
	"BEQ": true, "BNE": true, "BCS": true, "BHS": true,
	"BCC": true, "BLO": true, "BMI": true, "BPL": true,
	"BVS": true, "BVC": true, "BHI": true, "BLS": true,
	"BGE": true, "BLT": true, "BGT": true, "BLE": true,
	"CBZ": true, "CBNZ": true, "CBZW": true, "CBNZW": true,
	"TBZ": true, "TBNZ": true,
}

func isCondBranch(arch, mnemonic string) bool {
	switch arch {
	case "amd64":
		return strings.HasPrefix(mnemonic, "J") && mnemonic != "JMP"
	case "arm64":
		return arm64CondBranches[mnemonic]
	}
	return false
}

// TestFprBranchless disassembles a freshly compiled test binary and
// fails if any function of the floating-point emulation layer compiled
// to code containing a conditional branch.
// This turns the source-level branchless idioms inherited from the C
// reference into a checked property of the actual machine code, per
// architecture and Go release, instead of an assumption about the
// compiler.
func TestFprBranchless(t *testing.T) {
	arch := runtime.GOARCH
	if arch != "amd64" && arch != "arm64" {
		t.Skipf("no conditional-branch classifier for GOARCH=%s", arch)
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not available to build and disassemble")
	}

	// The binary `go test` runs is linked without a symbol table, so
	// it cannot be disassembled; compile a fresh test binary (which
	// keeps its symbols) with the same default build settings.
	exe := filepath.Join(t.TempDir(), "fprct.test")
	if out, err := exec.Command(goTool, "test", "-c", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("go test -c: %v\n%s", err, out)
	}

	out, err := exec.Command(goTool, "tool", "objdump", "-s", `go-falcon\.fpr[A-Z]`, exe).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go tool objdump: %v\n%s", err, ee.Stderr)
		}
		t.Fatalf("go tool objdump: %v", err)
	}

	branches := make(map[string][]string)
	seen := make(map[string]bool)
	current := ""
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if sym, ok := strings.CutPrefix(line, "TEXT "); ok {
			sym = strings.TrimSuffix(strings.Fields(sym)[0], "(SB)")
			current = sym[strings.LastIndex(sym, ".")+1:]
			seen[current] = true
			continue
		}
		// Columns (source location, pc, encoding, disassembly) are
		// separated by runs of tabs.
		var cols []string
		for _, f := range strings.Split(line, "\t") {
			if f = strings.TrimSpace(f); f != "" {
				cols = append(cols, f)
			}
		}
		if current == "" || len(cols) < 4 {
			continue
		}
		disasm := cols[3]
		if isCondBranch(arch, strings.Fields(disasm)[0]) {
			branches[current] = append(branches[current],
				fmt.Sprintf("%s: %s", cols[0], disasm))
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("reading objdump output: %v", err)
	}

	for name := range fprCTFuncs {
		if !seen[name] {
			t.Errorf("%s: no standalone symbol in the test binary; cannot verify", name)
			continue
		}
		if got := branches[name]; len(got) > 0 {
			t.Errorf("%s: %d conditional branch(es):\n\t%s",
				name, len(got), strings.Join(got, "\n\t"))
		}
	}
}
