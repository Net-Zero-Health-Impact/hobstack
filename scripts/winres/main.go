// winres writes the Windows resource with the application icon (a COFF .syso object, which go build picks up by itself
// when building for windows/amd64). Run it after changing assets/hobstack.ico:
//
//	go run ./scripts/winres assets/hobstack.ico cmd/hobstack/rsrc_windows_amd64.syso
//
// Standard library only. The format: the resource directory (type -> id -> language -> data) from the PE documentation,
// with icons as RT_ICON and their list as RT_GROUP_ICON; the fields with the data address (RVA) get relocations
// IMAGE_REL_AMD64_ADDR32NB against the .rsrc section symbol, and the linker puts in the real address.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

const (
	rtIcon      = 3
	rtGroupIcon = 14
	langNeutral = 0x0409 // en-US, like most applications
	relAddr32NB = 3      // IMAGE_REL_AMD64_ADDR32NB
	machineAMD  = 0x8664
)

type icoImage struct {
	width, height, colors byte
	planes, bitCount      uint16
	data                  []byte
}

// readICO reads an .ico file (ICONDIR + entries + PNG or BMP images).
func readICO(b []byte) ([]icoImage, error) {
	if len(b) < 6 || binary.LittleEndian.Uint16(b[2:]) != 1 {
		return nil, errors.New("not an .ico file")
	}
	n := int(binary.LittleEndian.Uint16(b[4:]))
	var out []icoImage
	for i := range n {
		e := 6 + 16*i
		if e+16 > len(b) {
			return nil, errors.New("truncated .ico")
		}
		size := binary.LittleEndian.Uint32(b[e+8:])
		off := binary.LittleEndian.Uint32(b[e+12:])
		if uint64(off)+uint64(size) > uint64(len(b)) {
			return nil, errors.New("bad image offset in .ico")
		}
		out = append(out, icoImage{width: b[e], height: b[e+1], colors: b[e+2],
			planes: binary.LittleEndian.Uint16(b[e+4:]), bitCount: binary.LittleEndian.Uint16(b[e+6:]),
			data: b[off : off+size]})
	}
	return out, nil
}

// leaf: a resource (type, id) with its data.
type leaf struct {
	typ, id uint32
	data    []byte
}

func groupIcon(imgs []icoImage) []byte {
	var g bytes.Buffer
	binary.Write(&g, binary.LittleEndian, [3]uint16{0, 1, uint16(len(imgs))})
	for i, im := range imgs {
		g.Write([]byte{im.width, im.height, im.colors, 0})
		binary.Write(&g, binary.LittleEndian, im.planes)
		binary.Write(&g, binary.LittleEndian, im.bitCount)
		binary.Write(&g, binary.LittleEndian, uint32(len(im.data)))
		binary.Write(&g, binary.LittleEndian, uint16(i+1)) // the RT_ICON id
	}
	return g.Bytes()
}

// rsrc builds the content of the .rsrc section and the positions of the fields that need relocation.
func rsrc(leaves []leaf) ([]byte, []uint32) {
	// types in ascending order (a format requirement), each with its ids
	types := []uint32{}
	byType := map[uint32][]leaf{}
	for _, l := range leaves {
		if _, ok := byType[l.typ]; !ok {
			types = append(types, l.typ)
		}
		byType[l.typ] = append(byType[l.typ], l)
	}
	dirSize := func(entries int) int { return 16 + 8*entries }

	// layout: root, type directories, id directories (one language each), data entries, data
	off := dirSize(len(types))
	typeOff := map[uint32]int{}
	for _, t := range types {
		typeOff[t] = off
		off += dirSize(len(byType[t]))
	}
	langOff := make([]int, len(leaves))
	for i := range leaves {
		langOff[i] = off
		off += dirSize(1)
	}
	entryOff := make([]int, len(leaves))
	for i := range leaves {
		entryOff[i] = off
		off += 16
	}
	dataOff := make([]int, len(leaves))
	for i, l := range leaves {
		off = (off + 7) &^ 7
		dataOff[i] = off
		off += len(l.data)
	}
	buf := make([]byte, off)
	le := binary.LittleEndian
	dir := func(at, entries int) {
		le.PutUint16(buf[at+14:], uint16(entries)) // NumberOfIdEntries; the other fields 0
	}
	entry := func(at int, id uint32, target int, sub bool) {
		le.PutUint32(buf[at:], id)
		v := uint32(target)
		if sub {
			v |= 0x80000000
		}
		le.PutUint32(buf[at+4:], v)
	}

	dir(0, len(types))
	k := 0
	for ti, t := range types {
		entry(16+8*ti, t, typeOff[t], true)
		dir(typeOff[t], len(byType[t]))
		for j := range byType[t] {
			// leaves are grouped by type in the order of byType; k counts in the same order
			i := k
			k++
			entry(typeOff[t]+16+8*j, leaves[i].id, langOff[i], true)
			dir(langOff[i], 1)
			entry(langOff[i]+16, langNeutral, entryOff[i], false)
			le.PutUint32(buf[entryOff[i]:], uint32(dataOff[i])) // RVA: relocated
			le.PutUint32(buf[entryOff[i]+4:], uint32(len(leaves[i].data)))
			copy(buf[dataOff[i]:], leaves[i].data)
		}
	}
	relocs := make([]uint32, len(leaves))
	for i := range leaves {
		relocs[i] = uint32(entryOff[i])
	}
	return buf, relocs
}

// coff packs the .rsrc section into a COFF object for amd64.
func coff(sec []byte, relocs []uint32) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	const fileHdr, secHdr = 20, 40
	rawAt := fileHdr + secHdr
	relAt := rawAt + len(sec)
	symAt := relAt + 10*len(relocs)
	// file header
	binary.Write(&b, le, uint16(machineAMD))
	binary.Write(&b, le, uint16(1)) // one section
	binary.Write(&b, le, uint32(0)) // TimeDateStamp: reproducible build
	binary.Write(&b, le, uint32(symAt))
	binary.Write(&b, le, uint32(1)) // one symbol
	binary.Write(&b, le, uint16(0)) // SizeOfOptionalHeader
	binary.Write(&b, le, uint16(0)) // Characteristics
	// section header
	b.WriteString(".rsrc\x00\x00\x00")
	binary.Write(&b, le, uint32(0)) // VirtualSize
	binary.Write(&b, le, uint32(0)) // VirtualAddress
	binary.Write(&b, le, uint32(len(sec)))
	binary.Write(&b, le, uint32(rawAt))
	binary.Write(&b, le, uint32(relAt))
	binary.Write(&b, le, uint32(0)) // PointerToLinenumbers
	binary.Write(&b, le, uint16(len(relocs)))
	binary.Write(&b, le, uint16(0))
	binary.Write(&b, le, uint32(0x40000040)) // initialized data, read
	b.Write(sec)
	for _, r := range relocs {
		binary.Write(&b, le, r)
		binary.Write(&b, le, uint32(0)) // symbol 0 = .rsrc
		binary.Write(&b, le, uint16(relAddr32NB))
	}
	// section symbol
	b.WriteString(".rsrc\x00\x00\x00")
	binary.Write(&b, le, uint32(0)) // Value
	binary.Write(&b, le, uint16(1)) // SectionNumber
	binary.Write(&b, le, uint16(0)) // Type
	b.WriteByte(3)                  // IMAGE_SYM_CLASS_STATIC
	b.WriteByte(0)                  // no auxiliary symbols
	binary.Write(&b, le, uint32(4)) // empty string table
	return b.Bytes()
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go run ./scripts/winres <icon.ico> <out.syso>")
		os.Exit(2)
	}
	ico, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	imgs, err := readICO(ico)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var leaves []leaf
	for i, im := range imgs {
		leaves = append(leaves, leaf{typ: rtIcon, id: uint32(i + 1), data: im.data})
	}
	leaves = append(leaves, leaf{typ: rtGroupIcon, id: 1, data: groupIcon(imgs)})
	sec, relocs := rsrc(leaves)
	if err := os.WriteFile(os.Args[2], coff(sec, relocs), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s: %d icons, %d bytes of resources\n", os.Args[2], len(imgs), len(sec))
}
