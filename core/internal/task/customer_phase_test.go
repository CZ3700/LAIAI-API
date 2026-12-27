package task

import "testing"

func TestM02UnboundCustomerPhase(t *testing.T) {
	for _, test := range []struct {
		name string
		set  func(*Task)
		want string
	}{
		{"unacknowledged", func(*Task) {}, phaseConfirming},
		{"confirmed binding", func(t *Task) { t.UpstreamTaskID = "remote" }, phaseDispatching},
		{"synchronous upload", func(t *Task) { t.Provider, t.Model, t.Action = "midjourney", "mj_upload", "upload-discord-images" }, phaseDispatching},
		{"cancellation", func(t *Task) { t.Phase = phaseCancelPending }, phaseCancelPending},
		{"legacy", func(t *Task) { t.WorkflowVersion = 1 }, phaseDispatching},
		{"reserved", func(t *Task) { t.Phase = phaseReserved }, phaseReserved},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := &taskRun{Phase: phaseDispatching, Stage: 1, Revision: 2}
			entry := Task{Status: StatusQueued}
			entry.attachRun(run)
			test.set(&entry)
			if err := new(Service).loadCustomerView(t.Context(), &entry, nil); err != nil {
				t.Fatal(err)
			}
			reason := ""
			if test.want == phaseConfirming {
				reason = "acceptance_unknown"
			}
			if entry.Phase != test.want || entry.ReasonCode != reason || entry.Status != StatusQueued ||
				run.Phase != phaseDispatching || run.ReasonCode != "" || run.Revision != 2 {
				t.Fatalf("view=%s/%s, original=%s/%s", entry.Phase, entry.ReasonCode, run.Phase, run.ReasonCode)
			}
		})
	}
}
