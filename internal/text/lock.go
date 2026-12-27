package text

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
)

// lock opens a document that is locked without a password: anybody may read it, and a program only asks not to
// print or to change it.
type lock struct {
	key []byte
	// how is the way in which data and texts are locked: "", "V2", "AESV2" or "AESV3".
	ofData, ofText string
}

var filler = []byte("\x28\xBF\x4E\x5E\x4E\x75\x8A\x41\x64\x00\x4E\x56\xFF\xFA\x01\x08\x2E\x2E\x00\xB6\xD0\x68\x3E\x80\x2F\x0C\xA9\xFE\x64\x53\x69\x7A")

func (d *pdf) unlock() (err error) {
	if d.trailer["Encrypt"] != nil {
		d.lock, err = d.key()
	}
	return err
}

func (d *pdf) key() (*lock, error) {
	e := d.dict(d.trailer["Encrypt"])
	if e == nil || d.get(e["Filter"]) != name("Standard") {
		return nil, ErrLocked
	}
	text := func(k name) []byte { s, _ := d.get(e[k]).(string); return []byte(s) }
	v, r, bits := int(d.number(e["V"], 0)), int(d.number(e["R"], 0)), int(d.number(e["Length"], 40))
	k := &lock{ofData: "V2", ofText: "V2"}
	if v >= 4 {
		how := func(which name) string {
			f, _ := d.get(e[which]).(name)
			m, _ := d.get(d.dict(d.dict(e["CF"])[f])["CFM"]).(name)
			if f == "" || f == "Identity" || m == "None" {
				return ""
			}
			return string(m)
		}
		k.ofData, k.ofText = how("StmF"), how("StrF")
		bits = 128
	}
	if v == 1 {
		bits = 40
	}
	if bits < 40 || bits > 256 || bits%8 != 0 {
		return nil, ErrLocked
	}
	o, u := text("O"), text("U")
	if r >= 5 {
		if len(u) < 48 {
			return nil, ErrLocked
		}
		hash := hash5
		if r >= 6 {
			hash = hash6
		}
		if !bytes.Equal(hash(u[32:40]), u[:32]) {
			return nil, ErrLocked
		}
		block, err := aes.NewCipher(hash(u[40:48]))
		packed := text("UE")
		if err != nil || len(packed) < 32 {
			return nil, ErrLocked
		}
		k.key = make([]byte, 32)
		cipher.NewCBCDecrypter(block, make([]byte, 16)).CryptBlocks(k.key, packed[:32])
		return k, nil
	}
	if len(o) < 32 || len(u) < 32 {
		return nil, ErrLocked
	}
	ids, _ := d.get(d.trailer["ID"]).([]any)
	id := ""
	if len(ids) > 0 {
		id, _ = d.get(ids[0]).(string)
	}
	h := md5.New()
	h.Write(filler)
	h.Write(o[:32])
	_ = binary.Write(h, binary.LittleEndian, uint32(int64(d.number(e["P"], 0))))
	h.Write([]byte(id))
	if plain, is := d.get(e["EncryptMetadata"]).(bool); r >= 4 && is && !plain {
		h.Write([]byte{0xff, 0xff, 0xff, 0xff})
	}
	key := h.Sum(nil)
	n := 5
	if r >= 3 {
		n = min(bits/8, 16)
		for range 50 {
			sum := md5.Sum(key[:n])
			key = sum[:]
		}
	}
	k.key = key[:n]
	// The document says itself whether this is the right one.
	if r == 2 {
		got := make([]byte, 32)
		c, _ := rc4.NewCipher(k.key)
		c.XORKeyStream(got, filler)
		if !bytes.Equal(got, u[:32]) {
			return nil, ErrLocked
		}
		return k, nil
	}
	sum := md5.Sum(append(bytes.Clone(filler), id...))
	got := sum[:]
	for i := range 20 {
		mixed := bytes.Clone(k.key)
		for j := range mixed {
			mixed[j] ^= byte(i)
		}
		c, _ := rc4.NewCipher(mixed)
		c.XORKeyStream(got, got)
	}
	if !bytes.Equal(got, u[:16]) {
		return nil, ErrLocked
	}
	return k, nil
}

func hash5(salt []byte) []byte { sum := sha256.Sum256(salt); return sum[:] }

// hash6 is the one of PDF 2.0, for no password.
func hash6(salt []byte) []byte {
	k := hash5(salt)
	for i := 0; ; i++ {
		data := bytes.Repeat(k, 64)
		block, _ := aes.NewCipher(k[:16])
		cipher.NewCBCEncrypter(block, k[16:32]).CryptBlocks(data, data)
		sum := 0
		for _, c := range data[:16] {
			sum += int(c)
		}
		switch sum % 3 {
		case 0:
			s := sha256.Sum256(data)
			k = s[:]
		case 1:
			s := sha512.Sum384(data)
			k = s[:]
		case 2:
			s := sha512.Sum512(data)
			k = s[:]
		}
		if i >= 63 && int(data[len(data)-1]) <= i-31 {
			return k[:32]
		}
	}
}

func (k *lock) data(raw []byte, of ref, d dict) []byte {
	if d["Type"] == name("Metadata") {
		// It may be open to all, and nobody asks for it here.
		return raw
	}
	return k.with(k.ofData, raw, of)
}

// open unlocks the texts in an object.
func (k *lock) open(v any, of ref) any {
	switch v := v.(type) {
	case string:
		return string(k.with(k.ofText, []byte(v), of))
	case []any:
		for i := range v {
			v[i] = k.open(v[i], of)
		}
	case dict:
		for i := range v {
			v[i] = k.open(v[i], of)
		}
	}
	return v
}

func (k *lock) with(how string, raw []byte, of ref) []byte {
	if how == "" || len(raw) == 0 {
		return raw
	}
	key := k.key
	if how != "AESV3" {
		h := md5.New()
		h.Write(k.key)
		h.Write([]byte{byte(of.number), byte(of.number >> 8), byte(of.number >> 16), byte(of.generation), byte(of.generation >> 8)})
		if how == "AESV2" {
			h.Write([]byte("sAlT"))
		}
		key = h.Sum(nil)[:min(len(k.key)+5, 16)]
	}
	if how == "V2" {
		out := make([]byte, len(raw))
		if c, err := rc4.NewCipher(key); err == nil {
			c.XORKeyStream(out, raw)
		}
		return out
	}
	block, err := aes.NewCipher(key)
	if err != nil || len(raw) < 32 {
		return nil
	}
	start, body := raw[:16], raw[16:len(raw)-len(raw)%16]
	out := make([]byte, len(body))
	cipher.NewCBCDecrypter(block, start).CryptBlocks(out, body)
	if n := int(out[len(out)-1]); n >= 1 && n <= 16 {
		out = out[:len(out)-n]
	}
	return out
}
