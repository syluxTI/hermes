package parsers

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// Leitor mínimo do contêiner OLE2 (Compound File Binary), o invólucro dos arquivos XLS e dos
// XLSX protegidos por senha. Lê só o necessário — a lista de fluxos da raiz e o conteúdo de um
// fluxo — com todas as cadeias de setores limitadas, para que arquivo corrompido ou malicioso
// não cause laço infinito nem alocação desmedida.

var ole2Magic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

const (
	cfbEndOfChain  = 0xFFFFFFFE
	cfbFreeSector  = 0xFFFFFFFF
	cfbNoStream    = 0xFFFFFFFF
	cfbHeaderSize  = 512
	cfbDirEntry    = 128
	cfbMaxDirItems = 65_536
)

var errCFB = errors.New("contêiner OLE2 inválido")

func hasOLE2Magic(data []byte) bool { return bytes.HasPrefix(data, ole2Magic) }

type cfbEntry struct {
	name  string
	kind  byte // 1 pasta, 2 fluxo, 5 raiz
	left  uint32
	right uint32
	child uint32
	start uint32
	size  uint64
}

type cfbFile struct {
	data       []byte
	sectorSize int
	miniSize   int
	cutoff     uint64
	fat        []uint32
	miniFAT    []uint32
	entries    []cfbEntry
	// rootItems são os índices, em entries, dos itens diretamente sob a raiz.
	rootItems  []int
	miniStream []byte
}

func openCFB(data []byte) (*cfbFile, error) {
	if len(data) < cfbHeaderSize || !hasOLE2Magic(data) {
		return nil, fmt.Errorf("%w: cabeçalho ausente", errCFB)
	}
	le := binary.LittleEndian
	sectorShift := le.Uint16(data[30:])
	miniShift := le.Uint16(data[32:])
	if (sectorShift != 9 && sectorShift != 12) || miniShift != 6 {
		return nil, fmt.Errorf("%w: tamanho de setor inesperado", errCFB)
	}
	c := &cfbFile{
		data:       data,
		sectorSize: 1 << sectorShift,
		miniSize:   1 << miniShift,
		cutoff:     uint64(le.Uint32(data[56:])),
	}
	maxSectors := len(data)/c.sectorSize + 1

	// A lista de setores da FAT começa no cabeçalho (109 posições) e continua na cadeia DIFAT.
	var fatSectors []uint32
	for i := 0; i < 109; i++ {
		id := le.Uint32(data[76+4*i:])
		if id < cfbEndOfChain {
			fatSectors = append(fatSectors, id)
		}
	}
	difat := le.Uint32(data[68:])
	perSector := c.sectorSize/4 - 1
	for steps := 0; difat < cfbEndOfChain; steps++ {
		if steps > maxSectors {
			return nil, fmt.Errorf("%w: cadeia DIFAT circular", errCFB)
		}
		sector, err := c.sector(difat)
		if err != nil {
			return nil, err
		}
		for i := 0; i < perSector && 4*i+4 <= len(sector); i++ {
			if id := le.Uint32(sector[4*i:]); id < cfbEndOfChain {
				fatSectors = append(fatSectors, id)
			}
		}
		if len(sector) < c.sectorSize {
			break
		}
		difat = le.Uint32(sector[4*perSector:])
	}
	if len(fatSectors) > maxSectors {
		return nil, fmt.Errorf("%w: FAT maior que o arquivo", errCFB)
	}
	for _, id := range fatSectors {
		sector, err := c.sector(id)
		if err != nil {
			return nil, err
		}
		for i := 0; 4*i+4 <= len(sector); i++ {
			c.fat = append(c.fat, le.Uint32(sector[4*i:]))
		}
	}

	dir, err := c.chain(le.Uint32(data[48:]), c.fat, c.sector, -1)
	if err != nil {
		return nil, err
	}
	for off := 0; off+cfbDirEntry <= len(dir) && len(c.entries) < cfbMaxDirItems; off += cfbDirEntry {
		raw := dir[off : off+cfbDirEntry]
		entry := cfbEntry{
			kind:  raw[66],
			left:  le.Uint32(raw[68:]),
			right: le.Uint32(raw[72:]),
			child: le.Uint32(raw[76:]),
			start: le.Uint32(raw[116:]),
			size:  le.Uint64(raw[120:]),
		}
		if sectorShift == 9 {
			// Na versão 3 só os 32 bits baixos do tamanho valem.
			entry.size &= 0xFFFFFFFF
		}
		if n := int(le.Uint16(raw[64:])); n >= 2 && n <= 64 {
			units := make([]uint16, (n-2)/2)
			for i := range units {
				units[i] = le.Uint16(raw[2*i:])
			}
			entry.name = string(utf16.Decode(units))
		}
		c.entries = append(c.entries, entry)
	}
	if len(c.entries) == 0 || c.entries[0].kind != 5 {
		return nil, fmt.Errorf("%w: diretório sem raiz", errCFB)
	}

	// Os itens da raiz formam uma árvore binária de irmãos a partir de root.child.
	visited := make(map[uint32]bool)
	pending := []uint32{c.entries[0].child}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if id == cfbNoStream || int(id) >= len(c.entries) || visited[id] {
			continue
		}
		visited[id] = true
		c.rootItems = append(c.rootItems, int(id))
		pending = append(pending, c.entries[id].left, c.entries[id].right)
	}

	// O minifluxo, onde ficam os fluxos pequenos, é o conteúdo da própria raiz.
	root := c.entries[0]
	if root.size > 0 && root.start < cfbEndOfChain {
		if root.size > uint64(len(data)) {
			return nil, fmt.Errorf("%w: minifluxo maior que o arquivo", errCFB)
		}
		c.miniStream, err = c.chain(root.start, c.fat, c.sector, int(root.size))
		if err != nil {
			return nil, err
		}
		miniFATBytes, err := c.chain(le.Uint32(data[60:]), c.fat, c.sector, -1)
		if err != nil {
			return nil, err
		}
		for i := 0; 4*i+4 <= len(miniFATBytes); i++ {
			c.miniFAT = append(c.miniFAT, le.Uint32(miniFATBytes[4*i:]))
		}
	}
	return c, nil
}

// sector devolve o setor de número id. O último setor do arquivo pode vir incompleto.
func (c *cfbFile) sector(id uint32) ([]byte, error) {
	off := (int64(id) + 1) * int64(c.sectorSize)
	if off >= int64(len(c.data)) {
		return nil, fmt.Errorf("%w: setor %d fora do arquivo (arquivo truncado)", errCFB, id)
	}
	end := min(off+int64(c.sectorSize), int64(len(c.data)))
	return c.data[off:end], nil
}

func (c *cfbFile) miniSector(id uint32) ([]byte, error) {
	off := int64(id) * int64(c.miniSize)
	if off >= int64(len(c.miniStream)) {
		return nil, fmt.Errorf("%w: minissetor %d fora do minifluxo", errCFB, id)
	}
	end := min(off+int64(c.miniSize), int64(len(c.miniStream)))
	return c.miniStream[off:end], nil
}

// chain concatena os setores de uma cadeia. size negativo lê a cadeia inteira; caso contrário
// o resultado tem exatamente size bytes. O número de passos é limitado pelo tamanho da tabela,
// o que impede laço em cadeia circular.
func (c *cfbFile) chain(start uint32, table []uint32, read func(uint32) ([]byte, error), size int) ([]byte, error) {
	var out []byte
	if size > 0 {
		out = make([]byte, 0, size)
	}
	id := start
	for steps := 0; id < cfbEndOfChain; steps++ {
		if steps > len(table) {
			return nil, fmt.Errorf("%w: cadeia de setores circular", errCFB)
		}
		if int(id) >= len(table) {
			return nil, fmt.Errorf("%w: setor %d fora da tabela de alocação", errCFB, id)
		}
		sector, err := read(id)
		if err != nil {
			return nil, err
		}
		out = append(out, sector...)
		if size >= 0 && len(out) >= size {
			return out[:size], nil
		}
		id = table[id]
	}
	if size >= 0 && len(out) < size {
		return nil, fmt.Errorf("%w: fluxo mais curto que o tamanho declarado (arquivo truncado)", errCFB)
	}
	return out, nil
}

// rootStream devolve o fluxo da raiz com um dos nomes dados (sem diferenciar maiúsculas).
func (c *cfbFile) rootStream(names ...string) *cfbEntry {
	for _, name := range names {
		for _, idx := range c.rootItems {
			if entry := &c.entries[idx]; entry.kind == 2 && strings.EqualFold(entry.name, name) {
				return entry
			}
		}
	}
	return nil
}

// read devolve o conteúdo de um fluxo.
func (c *cfbFile) read(entry *cfbEntry) ([]byte, error) {
	if entry.size == 0 {
		return nil, nil
	}
	if entry.size > uint64(len(c.data)) {
		return nil, fmt.Errorf("%w: fluxo %q maior que o arquivo", errCFB, entry.name)
	}
	if entry.size < c.cutoff {
		return c.chain(entry.start, c.miniFAT, c.miniSector, int(entry.size))
	}
	return c.chain(entry.start, c.fat, c.sector, int(entry.size))
}
