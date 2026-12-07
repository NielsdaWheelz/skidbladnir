package agentcontrol

import (
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestPartialScreenReadings(t *testing.T) {
	for _, test := range []struct {
		read reading
		want api.StatusReason
	}{
		{codexOverlay(api.InteractionPermission), api.ReasonPartial},
		{reading{activity: api.ActivityWorking, interaction: api.InteractionUnknown, interactionCause: causeClipped}, api.ReasonEvidenceClipped},
		{reading{activity: api.ActivityUnknown, activityCause: causeConflict, interaction: api.InteractionNone, notice: api.NoticeError}, api.ReasonEvidenceConflict},
		{unknownReading(causeUnrecognized), api.ReasonLayoutUnknown},
	} {
		status := test.read.status()
		if !status.Valid() || status.Source != api.SourceScreen || status.Reason != test.want ||
			status.Activity != test.read.activity || status.Interaction != test.read.interaction || status.Notice != test.read.notice {
			t.Errorf("read %+v produced %+v, want all observed facts and reason %q", test.read, status, test.want)
		}
	}
}
