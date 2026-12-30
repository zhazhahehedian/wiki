package feishubot

import (
	"bytes"
	"encoding/json"
	"strconv"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// The Feishu SDK's pbbp2 frame uses fields 1–4 for routing, 5 for repeated
// headers, and 8 for payload. Preserve the incoming envelope (including
// unknown fields) when acknowledging an event, replacing only its payload.
// https://github.com/larksuite/oapi-sdk-go/blob/v3_main/ws/pbbp2.pb.go
type frame struct {
	method            uint64
	headers           map[string]string
	envelope, payload []byte
}

const maxEventSize = 1 << 20

func wireBytes(raw []byte, field protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(raw, field, protowire.BytesType), value)
}

func wireHeader(raw []byte, key, value string) []byte {
	h := wireBytes(nil, 1, []byte(key))
	return wireBytes(raw, 5, wireBytes(h, 2, []byte(value)))
}

func pingFrame(serviceID uint64) []byte {
	var raw []byte
	for i, n := range []uint64{0, 0, serviceID, 0} {
		raw = protowire.AppendVarint(protowire.AppendTag(raw, protowire.Number(i+1), protowire.VarintType), n)
	}
	return wireHeader(raw, "type", "ping")
}

func (f frame) ack(code int, started time.Time) []byte {
	data, _ := json.Marshal(map[string]any{"code": code, "headers": nil, "data": nil})
	raw := wireHeader(f.envelope, "biz_rt", strconv.FormatInt(time.Since(started).Milliseconds(), 10))
	return wireBytes(raw, 8, data)
}

func readHeader(raw []byte) (string, string, error) {
	var key, value string
	for len(raw) > 0 {
		field, typ, n := protowire.ConsumeTag(raw)
		if n < 0 || typ != protowire.BytesType {
			return "", "", errTransport
		}
		v, m := protowire.ConsumeString(raw[n:])
		if m < 0 {
			return "", "", errTransport
		}
		switch field {
		case 1:
			key = v
		case 2:
			value = v
		}
		raw = raw[n+m:]
	}
	if key == "" {
		return "", "", errTransport
	}
	return key, value, nil
}

func decodeFrame(raw []byte) (frame, error) {
	f := frame{headers: make(map[string]string)}
	var required uint8
	for len(raw) > 0 {
		field, typ, n := protowire.ConsumeTag(raw)
		if n < 0 {
			return frame{}, errTransport
		}
		m := protowire.ConsumeFieldValue(field, typ, raw[n:])
		if m < 0 {
			return frame{}, errTransport
		}
		switch field {
		case 1, 2, 3, 4:
			if typ != protowire.VarintType {
				return frame{}, errTransport
			}
			required |= 1 << (field - 1)
			if field == 4 {
				f.method, _ = protowire.ConsumeVarint(raw[n:])
			}
		case 5, 8:
			if typ != protowire.BytesType {
				return frame{}, errTransport
			}
			body, _ := protowire.ConsumeBytes(raw[n:])
			if field == 8 {
				f.payload = body
			} else {
				key, value, err := readHeader(body)
				if err != nil {
					return frame{}, err
				}
				f.headers[key] = value
			}
		}
		if field != 8 {
			if len(f.envelope)+n+m > 32<<10 {
				return frame{}, errTransport
			}
			f.envelope = append(f.envelope, raw[:n+m]...)
		}
		raw = raw[n+m:]
	}
	if required != 15 {
		return frame{}, errTransport
	}
	return f, nil
}

type partialEvent struct {
	until       time.Time
	parts       [][]byte
	size, count int
}

// Split delivery is per message_id and per socket. Accept reordered and
// duplicate fragments but cap memory even if the final piece never arrives.
type fragments map[string]*partialEvent

func (all fragments) combine(f frame) ([]byte, error) {
	if f.headers["sum"] == "" || f.headers["sum"] == "1" {
		return f.payload, nil
	}
	id := f.headers["message_id"]
	sum, err := strconv.Atoi(f.headers["sum"])
	seq, seqErr := strconv.Atoi(f.headers["seq"])
	if err != nil || seqErr != nil || sum < 2 || sum > 128 || seq < 0 || seq >= sum || id == "" || len(id) > 256 || len(f.payload) == 0 {
		return nil, errTransport
	}
	now := time.Now()
	for key, p := range all {
		if !now.Before(p.until) {
			delete(all, key)
		}
	}
	p := all[id]
	if p == nil {
		if len(all) >= 8 {
			return nil, errTransport
		}
		p = &partialEvent{until: now.Add(10 * time.Second), parts: make([][]byte, sum)}
		all[id] = p
	}
	if len(p.parts) != sum {
		return nil, errTransport
	}
	if p.parts[seq] != nil {
		if !bytes.Equal(p.parts[seq], f.payload) {
			return nil, errTransport
		}
		return nil, nil
	}
	p.size += len(f.payload)
	if p.size > maxEventSize {
		return nil, errTransport
	}
	p.parts[seq] = bytes.Clone(f.payload)
	p.count++
	if p.count != sum {
		return nil, nil
	}
	delete(all, id)
	return bytes.Join(p.parts, nil), nil
}
