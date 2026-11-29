// Package qr is a small QR Code encoder (byte mode, error correction level M).
// It exists so the server can show a TOTP enrollment code without a third-party
// dependency. The algorithm follows ISO/IEC 18004 (model 2), versions 1–40.
package qr

import (
	"errors"
	"fmt"
	"strings"
)

// Code is an encoded symbol; Size×Size modules, true = dark.
type Code struct {
	Version int
	Size    int
	Mask    int
	mod     [][]bool
	fn      [][]bool
}

// Dark reports whether the module at column x, row y is dark.
func (c *Code) Dark(x, y int) bool { return c.mod[y][x] }

// Error correction level M tables, indexed by version.
var eccPerBlock = [41]int{-1, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28}
var numBlocks = [41]int{-1, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49}

const eclFormatBits = 0 // M

// ErrTooLong is returned when the data does not fit in version 40.
var ErrTooLong = errors.New("qr: data too long")

func rawDataModules(ver int) int {
	r := (16*ver+128)*ver + 64
	if ver >= 2 {
		na := ver/7 + 2
		r -= (25*na-10)*na - 55
		if ver >= 7 {
			r -= 36
		}
	}
	return r
}

func dataCodewords(ver int) int {
	return rawDataModules(ver)/8 - eccPerBlock[ver]*numBlocks[ver]
}

// Encode encodes text in byte mode, choosing the smallest version and the best mask.
func Encode(text string) (*Code, error) {
	data := []byte(text)
	ver := 0
	for v := 1; v <= 40; v++ {
		ccBits := 8
		if v >= 10 {
			ccBits = 16
		}
		if len(data) < 1<<ccBits && 4+ccBits+8*len(data) <= dataCodewords(v)*8 {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, ErrTooLong
	}
	ccBits := 8
	if ver >= 10 {
		ccBits = 16
	}

	// Bit stream: mode, count, data, terminator, padding.
	var bb bitBuf
	bb.add(0x4, 4)
	bb.add(len(data), ccBits)
	for _, b := range data {
		bb.add(int(b), 8)
	}
	capBits := dataCodewords(ver) * 8
	bb.add(0, min(4, capBits-len(bb)))
	bb.add(0, (8-len(bb)%8)%8)
	for pad := 0xEC; len(bb) < capBits; pad ^= 0xEC ^ 0x11 {
		bb.add(pad, 8)
	}
	cw := make([]byte, len(bb)/8)
	for i, bit := range bb {
		if bit {
			cw[i>>3] |= 1 << (7 - uint(i&7))
		}
	}

	c := &Code{Version: ver, Size: ver*4 + 17}
	c.mod = grid(c.Size)
	c.fn = grid(c.Size)
	c.drawFunctionPatterns()
	c.drawCodewords(c.addECCAndInterleave(cw))

	best, bestScore := 0, -1
	for m := range 8 {
		c.applyMask(m)
		c.drawFormatBits(m)
		if s := c.penalty(); bestScore < 0 || s < bestScore {
			best, bestScore = m, s
		}
		c.applyMask(m) // XOR again to undo
	}
	c.Mask = best
	c.applyMask(best)
	c.drawFormatBits(best)
	return c, nil
}

type bitBuf []bool

func (b *bitBuf) add(v, n int) {
	for i := n - 1; i >= 0; i-- {
		*b = append(*b, (v>>uint(i))&1 != 0)
	}
}

func grid(n int) [][]bool {
	g := make([][]bool, n)
	for i := range g {
		g[i] = make([]bool, n)
	}
	return g
}

func (c *Code) set(x, y int, dark bool) { c.mod[y][x] = dark; c.fn[y][x] = true }

func (c *Code) drawFunctionPatterns() {
	for i := 0; i < c.Size; i++ {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	c.finder(3, 3)
	c.finder(c.Size-4, 3)
	c.finder(3, c.Size-4)
	al := c.alignmentPositions()
	n := len(al)
	for i := range n {
		for j := range n {
			if (i == 0 && j == 0) || (i == 0 && j == n-1) || (i == n-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.set(al[i]+dx, al[j]+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	c.drawFormatBits(0) // reserve; overwritten after masking
	if c.Version >= 7 {
		rem := c.Version
		for range 12 {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := c.Version<<12 | rem
		for i := range 18 {
			bit := (bits>>uint(i))&1 != 0
			a, b := c.Size-11+i%3, i/3
			c.set(a, b, bit)
			c.set(b, a, bit)
		}
	}
}

func (c *Code) finder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			x, y := cx+dx, cy+dy
			if x >= 0 && x < c.Size && y >= 0 && y < c.Size {
				d := max(abs(dx), abs(dy))
				c.set(x, y, d != 2 && d != 4)
			}
		}
	}
}

func (c *Code) alignmentPositions() []int {
	if c.Version == 1 {
		return nil
	}
	na := c.Version/7 + 2
	step := (c.Version*8 + na*3 + 5) / (na*4 - 4) * 2
	out := make([]int, na)
	out[0] = 6
	for i, pos := na-1, c.Size-7; i >= 1; i, pos = i-1, pos-step {
		out[i] = pos
	}
	return out
}

func (c *Code) drawFormatBits(mask int) {
	data := eclFormatBits<<3 | mask
	rem := data
	for range 10 {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>uint(i))&1 != 0 }
	for i := 0; i <= 5; i++ {
		c.set(8, i, bit(i))
	}
	c.set(8, 7, bit(6))
	c.set(8, 8, bit(7))
	c.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, bit(i))
	}
	for i := range 8 {
		c.set(c.Size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, c.Size-15+i, bit(i))
	}
	c.set(8, c.Size-8, true)
}

func (c *Code) addECCAndInterleave(data []byte) []byte {
	nb, ecl := numBlocks[c.Version], eccPerBlock[c.Version]
	raw := rawDataModules(c.Version) / 8
	short := nb - raw%nb
	shortLen := raw / nb
	div := rsDivisor(ecl)
	blocks := make([][]byte, nb)
	k := 0
	for i := range nb {
		n := shortLen - ecl
		if i >= short {
			n++
		}
		dat := append([]byte(nil), data[k:k+n]...)
		k += n
		ecc := rsRemainder(dat, div)
		if i < short {
			dat = append(dat, 0)
		}
		blocks[i] = append(dat, ecc...)
	}
	out := make([]byte, 0, raw)
	for i := range blocks[0] {
		for j, b := range blocks {
			if i != shortLen-ecl || j >= short {
				out = append(out, b[i])
			}
		}
	}
	return out
}

func (c *Code) drawCodewords(data []byte) {
	i := 0
	for right := c.Size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < c.Size; vert++ {
			for j := range 2 {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = c.Size - 1 - vert
				}
				if !c.fn[y][x] && i < len(data)*8 {
					c.mod[y][x] = (data[i>>3]>>(7-uint(i&7)))&1 != 0
					i++
				}
			}
		}
	}
}

func (c *Code) applyMask(m int) {
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			var inv bool
			switch m {
			case 0:
				inv = (x+y)%2 == 0
			case 1:
				inv = y%2 == 0
			case 2:
				inv = x%3 == 0
			case 3:
				inv = (x+y)%3 == 0
			case 4:
				inv = (x/3+y/2)%2 == 0
			case 5:
				inv = x*y%2+x*y%3 == 0
			case 6:
				inv = (x*y%2+x*y%3)%2 == 0
			case 7:
				inv = ((x+y)%2+x*y%3)%2 == 0
			}
			if inv && !c.fn[y][x] {
				c.mod[y][x] = !c.mod[y][x]
			}
		}
	}
}

// penalty implements the four ISO 18004 mask evaluation rules.
func (c *Code) penalty() int {
	n, p := c.Size, 0
	line := func(get func(i int) bool) {
		run := 1
		for i := 1; i < n; i++ {
			if get(i) == get(i-1) {
				run++
				if run == 5 {
					p += 3
				} else if run > 5 {
					p++
				}
			} else {
				run = 1
			}
		}
		// 1:1:3:1:1 finder-like pattern with 4 light modules on either side
		pat := []bool{true, false, true, true, true, false, true}
		for i := 0; i+7 <= n; i++ {
			ok := true
			for k, v := range pat {
				if get(i+k) != v {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			light := func(a, b int) bool {
				for k := a; k < b; k++ {
					if k >= 0 && k < n && get(k) {
						return false
					}
				}
				return true
			}
			if light(i-4, i) || light(i+7, i+11) {
				p += 40
			}
		}
	}
	for y := range n {
		line(func(i int) bool { return c.mod[y][i] })
	}
	for x := range n {
		line(func(i int) bool { return c.mod[i][x] })
	}
	dark := 0
	for y := range n {
		for x := range n {
			if c.mod[y][x] {
				dark++
			}
			if x < n-1 && y < n-1 {
				v := c.mod[y][x]
				if v == c.mod[y][x+1] && v == c.mod[y+1][x] && v == c.mod[y+1][x+1] {
					p += 3
				}
			}
		}
	}
	total := n * n
	k := (abs(dark*20-total*10)+total-1)/total - 1
	p += max(0, k) * 10
	return p
}

func gfMul(x, y byte) byte {
	var z int
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>uint(i))&1) * int(x)
	}
	return byte(z)
}

func rsDivisor(degree int) []byte {
	r := make([]byte, degree)
	r[degree-1] = 1
	root := byte(1)
	for range degree {
		for j := range r {
			r[j] = gfMul(r[j], root)
			if j+1 < len(r) {
				r[j] ^= r[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return r
}

func rsRemainder(data, div []byte) []byte {
	r := make([]byte, len(div))
	for _, b := range data {
		f := b ^ r[0]
		copy(r, r[1:])
		r[len(r)-1] = 0
		for i := range r {
			r[i] ^= gfMul(div[i], f)
		}
	}
	return r
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Path returns an SVG path ("d" attribute) drawing every dark module as a unit
// square, offset by border modules. Use viewBox "0 0 Size+2b Size+2b".
func (c *Code) Path(border int) string {
	var sb strings.Builder
	for y := range c.Size {
		for x := 0; x < c.Size; x++ {
			if !c.mod[y][x] {
				continue
			}
			run := 1
			for x+run < c.Size && c.mod[y][x+run] {
				run++
			}
			fmt.Fprintf(&sb, "M%d %dh%dv1h-%dz", x+border, y+border, run, run)
			x += run - 1
		}
	}
	return sb.String()
}
