package idempotency

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

// MySQL JSON 可能将小数、科学计数和超大整数转换成浮点数。
// 仅对这类快照把原始 JSON 作为字符串保存。封装键带版本和行 ID，
// 普通结果、历史记录和 Redis 中的业务 JSON 沿用原格式。
func snapshotKey(id int64) string {
	return "__yomi_snapshot_v1:" + strconv.FormatInt(id, 10)
}

func encodeDBSnapshot(id int64, data []byte) ([]byte, error) {
	key := snapshotKey(id)
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return data, nil
		}
		if err != nil {
			return nil, err
		}
		switch v := token.(type) {
		case json.Number:
			if _, err := v.Int64(); err == nil {
				continue
			}
		case string:
			// 业务 JSON 恰好包含保留键时多包一层，读取时只解一层。
			if v != key {
				continue
			}
		default:
			continue
		}
		if !json.Valid(data) {
			return nil, errors.New("幂等响应不是有效 JSON")
		}
		return json.Marshal(map[string]string{key: string(data)})
	}
}

func decodeDBSnapshot(id int64, data []byte) ([]byte, error) {
	key := snapshotKey(id)
	if !bytes.Contains(data, []byte(key)) {
		return data, nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil || len(envelope) != 1 || envelope[key] == nil {
		return data, nil
	}
	var raw string
	if err := json.Unmarshal(envelope[key], &raw); err != nil || !json.Valid([]byte(raw)) {
		return nil, errors.New("幂等结果快照无法解码")
	}
	return []byte(raw), nil
}
