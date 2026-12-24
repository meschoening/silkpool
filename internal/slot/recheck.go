package slot

import (
	"context"

	"github.com/meschoening/silkpool/internal/node"
)

// CheckExposure runs the machine's exposure check alone (Check), as
// node.CheckExposure asks of a slot the node doesn't want (#508), and
// returns how it ended, with the hit's detail, as Ready's PrepareFailed
// has it, or why it couldn't run. It readies nothing: it doesn't keep the
// account or make a slot's folders, clean the account or ready the cache,
// and it waits for no slot to be idle. It starts no survey either, but
// goes by the latest, so a hit that only a new survey can clear stays
// until that survey.
func (s *Slots) CheckExposure(ctx context.Context) (node.CheckOutcome, string) {
	err := s.checkAlone(ctx)
	if err == nil {
		return node.CheckPassed, ""
	}
	if d, ok := exposedBy(err); ok {
		return node.CheckFound, d
	}
	return node.CheckFailed, detail(err)
}
