// 传输结构转换测试
//
// @author zwei
package recordwire

import (
	"testing"
)

// TestWireRecordNilCases 验证 wire 转换的空值边界
func TestWireRecordNilCases(t *testing.T) {
	if wire := FromRecord(nil); wire.TraceParent != "" || wire.Path != "" || wire.Method != "" {
		t.Fatalf("nil 记录应转出零值 wire，实际 %+v", wire)
	}
	if got := ToRecord(Record{}); got != nil {
		t.Fatalf("空 wire 应转出 nil，实际 %+v", got)
	}
}
