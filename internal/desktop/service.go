package desktop

import (
	"errors"
	"runtime"
)

type Service struct {
	pick func() (string, error)
}

func NewService(pick func() (string, error)) *Service { return &Service{pick: pick} }

func (s *Service) PickWorkspace() (string, error) {
	if s.pick == nil {
		return "", errors.New("folder picker unavailable")
	}
	path, err := s.pick()
	if err != nil {
		return "", errors.New("could not select folder")
	}
	return path, nil
}

type Info struct {
	Platform     string `json:"platform"`
	Architecture string `json:"architecture"`
}

func (*Service) Info() Info {
	return Info{Platform: runtime.GOOS, Architecture: runtime.GOARCH}
}
