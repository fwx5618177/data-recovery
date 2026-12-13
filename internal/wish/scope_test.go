package wish

import (
	"slices"
	"testing"
	"time"
)

func TestDoNotWidenUserScope(t *testing.T) {
	for _, q := range []string{"请找回D:、E:删除的报表", "请找回误删的D盘E盘年报", "检查存储，请不要归档冷数据", "不要找回误删的年报，先判断扩容", "把半年没动的冷数据上传", "打包最近30天的文件", "归档近30天的文件", "打包30天内的冷数据", "把1.5年前的冷数据归档", "归档-5天没动的冷数据"} {
		p, e := Build(t.Context(), q, "", time.Now())
		if e != nil || p.Kind != "clarify" {
			t.Error(q, p, e)
		}
	}
	p, e := Build(t.Context(), "找回误删的“2024年报.csv”，去年创建的", "", time.Now())
	if e != nil || p.Kind != "recover" || p.CreatedYear != time.Now().Year()-1 || !slices.Equal(p.Extensions, []string{"csv"}) || !slices.Equal(p.Keywords, []string{"2024年报"}) {
		t.Fatal(p, e)
	}
	p, e = Build(t.Context(), "找回误删的“备份.2024.csv”", "", time.Now())
	if e != nil || p.Kind != "recover" || !slices.Equal(p.Keywords, []string{"备份.2024"}) || !slices.Equal(p.Extensions, []string{"csv"}) {
		t.Fatal(p, e)
	}
	p, e = Build(t.Context(), "把五年前的冷数据分三份上传", "", time.Now())
	if e != nil || p.Kind != "archive" || p.Days != 1825 {
		t.Fatal(p, e)
	}
}
