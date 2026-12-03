package main

import (
	"strings"
	"testing"
)

// TestFillScriptTemplate 已知的两个占位符要替掉，不知道的三个要留着。
func TestFillScriptTemplate(t *testing.T) {
	out := fillScriptTemplate(scriptTemplateMarkdown, "industry-0.0.1-SNAPSHOT.jar", "/home/wuyuan/server/imaster")

	if strings.Contains(out, "{{JAR_NAME}}") {
		t.Error("Jar 名应当被替掉")
	}
	if !strings.Contains(out, "industry-0.0.1-SNAPSHOT.jar") {
		t.Error("Jar 名没替进去")
	}
	if strings.Contains(out, "{{REMOTE_DIR}}") {
		t.Error("远端目录应当被替掉")
	}
	if !strings.Contains(out, "/home/wuyuan/server/imaster") {
		t.Error("远端目录没替进去")
	}

	// 这三个只有用户知道，必须留着让他填
	for _, p := range []string{"{{PORT}}", "{{ACTIVE_PROFILE}}", "{{OOM_NAME}}"} {
		if !strings.Contains(out, p) {
			t.Errorf("占位符 %s 应当留着让用户填", p)
		}
	}
}

// TestScriptTemplateHasExplanation 模板里必须写清楚每个占位符填什么 ——
// 用户照着填才知道怎么用。
func TestScriptTemplateHasExplanation(t *testing.T) {
	// 原始模板里要有全部五个占位符
	for _, want := range []string{
		"占位符对照表",
		"{{JAR_NAME}}",
		"{{REMOTE_DIR}}",
		"{{PORT}}",
		"{{ACTIVE_PROFILE}}",
		"{{OOM_NAME}}",
	} {
		if !strings.Contains(scriptTemplateMarkdown, want) {
			t.Errorf("原始模板里应当提到 %q", want)
		}
	}

	// 替完以后，用户要自己填的那三个还在
	out := fillScriptTemplate(scriptTemplateMarkdown, "a.jar", "/opt/app")
	for _, want := range []string{"{{PORT}}", "{{ACTIVE_PROFILE}}", "{{OOM_NAME}}"} {
		if !strings.Contains(out, want) {
			t.Errorf("占位符 %s 应当留着让用户填", want)
		}
	}

	// 脚本本体要完整
	for _, want := range []string{"start()", "stop()", "restart()", "status()", "nohup", "JAR_HOME"} {
		if !strings.Contains(out, want) {
			t.Errorf("模板里应当包含 %q", want)
		}
	}
}
