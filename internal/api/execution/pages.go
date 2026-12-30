package protocol

import (
	"encoding/json"
	"errors"
)

// Register a complete snapshot. No partial list is meaningful to recovery.
func (s *Socket) SendReports(runtime, instance string, reports []Frame) error {
	return sendPages(runtime, instance, reports, 16<<20, s.Send)
}

func sendPages(runtime, instance string, reports []Frame, limit int, send func(Frame) error) error {
	for i := 0; ; i++ {
		page := Frame{Kind: "register", Runtime: runtime, Instance: instance, Page: &i, Last: true}
		header, err := json.Marshal(page)
		if err != nil {
			return err
		}
		// Reserve the reports property, array delimiters, commas and wsjson newline.
		size := len(header) + len(`,"reports":[]`) + 1
		if size >= limit {
			return errors.New("registration header exceeds frame size")
		}
		for n, report := range reports {
			body, err := json.Marshal(report)
			if err != nil {
				return err
			}
			size += len(body) + 1
			if size >= limit {
				if n == 0 {
					return errors.New("single recovery report exceeds frame size")
				}
				break
			}
			page.Reports = reports[:n+1]
		}
		reports = reports[len(page.Reports):]
		page.Last = len(reports) == 0
		if err := send(page); err != nil || page.Last {
			return err
		}
	}
}

func (s *Socket) ReceiveReports(hello Frame) ([]Frame, error) {
	var reports []Frame
	for i := 0; ; i++ {
		p, err := s.Receive()
		if err != nil {
			return nil, err
		}
		if p.Kind != "register" || p.Instance != hello.Instance || p.Runtime != hello.Runtime || p.Page == nil || *p.Page != i || !p.Last && len(p.Reports) == 0 {
			return nil, errors.New("invalid recovery page")
		}
		for _, f := range p.Reports {
			if f.ID == "" || len(f.Reports) != 0 || (!f.Terminal() && f.Kind != "status") {
				return nil, errors.New("invalid recovery item")
			}
		}
		reports = append(reports, p.Reports...)
		if p.Last {
			return reports, nil
		}
	}
}
