package agent

import "context"

func (s *runState) finalize(ctx context.Context, iteration int) error {
	if err := s.observe(ctx, iteration); err != nil {
		return err
	}
	if _, err := s.stream(ctx, iteration, "finalize", nil); err != nil {
		return err
	}
	return s.requireAnswer()
}
