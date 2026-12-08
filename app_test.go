package main

import (
	"strings"
	"testing"

	"deploytool/internal/deploy"
	"deploytool/internal/wintask"
)

// TestDeployStatus 部署结果 → 历史状态。
//
// 关键：取消**不能**落到 failed —— 用户按了取消不是部署出错。
// 前端也靠这个状态区分「部署已取消」和「部署失败」。
func TestDeployStatus(t *testing.T) {
	cases := []struct {
		name string
		res  deploy.Result
		want string
	}{
		{"成功", deploy.Result{OK: true}, "success"},
		{"失败", deploy.Result{Err: "探活超时"}, "failed"},
		{"用户取消", deploy.Result{Err: "部署已取消"}, "cancelled"},
		{"取消的其它措辞", deploy.Result{Err: "操作被取消"}, "cancelled"},
		{"失败但已自动回滚", deploy.Result{Err: "探活超时", RolledBack: true}, "rolledback"},
		{"取消优先于回滚", deploy.Result{Err: "部署已取消", RolledBack: true}, "cancelled"},
	}
	for _, c := range cases {
		if got := deployStatus(c.res); got != c.want {
			t.Errorf("%s：deployStatus = %q，期望 %q", c.name, got, c.want)
		}
	}
}

// TestTaskStateFor 部署状态 → 任务栏图标状态的映射。
//
// 关键：取消**不能**映射成失败 —— 用户按了取消不是部署出错，
// 给个红叉会误导人。
func TestTaskStateFor(t *testing.T) {
	cases := []struct {
		status string
		want   wintask.State
	}{
		{"success", wintask.StateSuccess},
		{"failed", wintask.StateFailed},
		{"cancelled", wintask.StateIdle},
		{"", wintask.StateIdle},
		{"unknown", wintask.StateIdle},
	}
	for _, c := range cases {
		if got := taskStateFor(c.status); got != c.want {
			t.Errorf("taskStateFor(%q) = %v，期望 %v", c.status, got, c.want)
		}
	}
}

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
