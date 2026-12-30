package app

import (
	"bytes"
	"testing"
)

func TestLoadSchGroupsContext_ReusesSingleDocumentCurrent(t *testing.T) {
	t.Setenv("EASYEDA_WORKFLOW_DIR", t.TempDir())
	for _, docFlag := range []string{"", "page-1"} {
		t.Run("doc="+docFlag, func(t *testing.T) {
			docCurCalls, projCurCalls := 0, 0
			cfg, _, closeServer := newAutolayoutTestDaemon(t, func(_ int, c autolayoutTestCall) string {
				switch c.Action {
				case "document.current":
					docCurCalls++
					return `{"ok":true,"windowId":"w1","context":{"projectUuid":"proj-uuid-1","projectName":"demo-proj","documentUuid":"page-1","documentType":"schematic","tabId":"page-1@proj-uuid-1"},"result":{"uuid":"page-1","documentType":"schematic","parentProjectUuid":"proj-uuid-1"}}`
				case "project.current":
					projCurCalls++
					return `{"ok":true,"windowId":"w1","result":{"uuid":"proj-uuid-1","name":"demo-proj"}}`
				default:
					return `{"ok":true,"windowId":"w1","result":{}}`
				}
			})
			defer closeServer()
			cfg.doc = docFlag
			_, win, docUUID, project, _, _, err := loadSchGroupsContext(cfg, "w1")
			if err != nil {
				t.Fatalf("loadSchGroupsContext failed: %v", err)
			}
			if win != "w1" || docUUID != "page-1" || project != "demo-proj" {
				t.Fatalf("unexpected identity: win=%q doc=%q project=%q", win, docUUID, project)
			}
			if docCurCalls != 1 || projCurCalls != 0 {
				t.Fatalf("expected 1 document.current and 0 project.current, got doc=%d proj=%d", docCurCalls, projCurCalls)
			}
		})
	}
}

func TestSchGroupList_AvoidsDuplicateDocumentCurrent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		wantComps int
	}{
		{"text_empty", []string{"list"}, 0},
		{"json_empty", []string{"list", "--json"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("EASYEDA_WORKFLOW_DIR", t.TempDir())
			docCurCalls, projCurCalls, compCalls := 0, 0, 0
			cfg, _, closeServer := newAutolayoutTestDaemon(t, func(_ int, c autolayoutTestCall) string {
				switch c.Action {
				case "document.current":
					docCurCalls++
					return `{"ok":true,"windowId":"w1","context":{"projectUuid":"proj-uuid-1","projectName":"demo-proj","documentUuid":"page-1","documentType":"schematic","tabId":"page-1@proj-uuid-1"},"result":{"uuid":"page-1","documentType":"schematic","parentProjectUuid":"proj-uuid-1"}}`
				case "project.current":
					projCurCalls++
					return `{"ok":true,"windowId":"w1","result":{"uuid":"proj-uuid-1","name":"demo-proj"}}`
				case "schematic.components.list":
					compCalls++
					return `{"ok":true,"windowId":"w1","context":{"projectUuid":"proj-uuid-1","projectName":"demo-proj","documentUuid":"page-1","documentType":"schematic","tabId":"page-1@proj-uuid-1"},"result":{"components":[]}}`
				default:
					return `{"ok":true,"windowId":"w1","result":{}}`
				}
			})
			defer closeServer()
			win := "w1"
			var stdout, stderr bytes.Buffer
			cmd := newSchGroupCmd(cfg, &win, &stdout, &stderr)
			cmd.SetArgs(tc.args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("sch group %v failed: %v stderr=%s", tc.args, err, stderr.String())
			}
			if docCurCalls != 1 || projCurCalls != 0 || compCalls != tc.wantComps {
				t.Fatalf("got docCur=%d projCur=%d comps=%d, want docCur=1 projCur=0 comps=%d",
					docCurCalls, projCurCalls, compCalls, tc.wantComps)
			}
		})
	}
}
