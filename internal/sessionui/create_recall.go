package sessionui

import (
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type createRecall struct {
	Machine     rememberedMachine `json:"machine"`
	Profile     string            `json:"profile"`
	Interface   api.LaunchMode    `json:"interface"`
	Directories map[string]string `json:"directories" required:"true"`
}

type rememberedMachine struct {
	Handle string `json:"handle"`
	Label  string `json:"label"`
}

type recallLaunch struct {
	machine   rememberedMachine
	profile   string
	mode      api.LaunchMode
	directory string
}

func readCreateRecall(path string) createRecall {
	data, err := privatefile.ReadAll(path)
	if err != nil {
		return createRecall{}
	}
	var r createRecall
	if strictjson.Decode(data, &r) != nil || r.Directories == nil || r.Machine.Label == "" || r.Profile == "" || !r.Interface.Valid() {
		return createRecall{}
	}
	if _, err := machine.Parse(r.Machine.Handle); err != nil {
		return createRecall{}
	}
	for handle, dir := range r.Directories {
		if _, err := machine.Parse(handle); err != nil {
			return createRecall{}
		}
		if path, _, _ := parseDirectoryDraft(dir); path != dir || path == "" {
			return createRecall{}
		}
	}
	return r
}

func (m *model) createRecallPath() string {
	return filepath.Join(m.client.StateDirectory(), "new-session.json")
}

func (m *model) captureRecall(request fleetclient.Request) *recallLaunch {
	if request.Kind != fleetclient.LaunchAgent || m.form.retained != nil {
		return nil
	}
	return &recallLaunch{rememberedMachine{m.form.machine.Handle, m.form.machine.Label}, request.Profile, request.Interface, request.CWD}
}

func (m *model) rememberSession(launch *recallLaunch) {
	if launch == nil {
		return
	}
	path := m.createRecallPath()
	r := readCreateRecall(path)
	r.Machine, r.Profile, r.Interface = launch.machine, launch.profile, launch.mode
	if r.Directories == nil {
		r.Directories = make(map[string]string)
	}
	if launch.directory != "" {
		r.Directories[launch.machine.Handle] = launch.directory
	}
	m.createRecall = r
	data, err := api.EncodeJSON(r)
	if err == nil {
		err = privatefile.WriteFile(path, data)
	}
	if err != nil {
		m.fail("could not remember the launch · " + err.Error())
	}
}
