package desktop

import "runtime"

type Service struct{}

type Info struct {
	Platform     string `json:"platform"`
	Architecture string `json:"architecture"`
}

func (*Service) Info() Info {
	return Info{Platform: runtime.GOOS, Architecture: runtime.GOARCH}
}
