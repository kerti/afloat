package backup

import (
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/offsite"
)

// ButtonResult is what the run that answered a press found (the contract's
// OffsiteButtonResult).
type ButtonResult string

const (
	ButtonNothingNew       ButtonResult = "nothing_new"
	ButtonUploadedExisting ButtonResult = "uploaded_existing"
	ButtonUploadedFresh    ButtonResult = "uploaded_fresh"
	ButtonFailed           ButtonResult = "failed"
)

// OffsiteButton is the answer to the last press.
type OffsiteButton struct {
	Result ButtonResult
	// Category is set only with ButtonFailed.
	Category offsite.Category
	At       time.Time
}

// OffsiteFailure is the streak of failed runs a destination is in.
type OffsiteFailure struct {
	Category offsite.Category
	Since    time.Time
	At       time.Time
}

// OffsiteLive is the uploader's memory of one Household: what the status route
// answers. Nothing in it is read from the settings file or the destination.
type OffsiteLive struct {
	Running, Pending bool
	Button           *OffsiteButton
	LastOffsiteAt    time.Time
	Failure          *OffsiteFailure
}

// press is one Household's press of Take a Backup now, from the press to the
// run that answers it. It is kept per Household and not per destination, so a
// Save that replaces the destination cannot lose it.
type press struct {
	pending bool
	// armedAt is the Household's run number when the last press was made: only a
	// run numbered above it answers.
	armedAt uint64
	// fresh holds the names of the Backups the presses since pending began wrote,
	// and uploaded whether anything was put since then by any run.
	fresh    map[string]struct{}
	uploaded bool
	button   *OffsiteButton
}

// Live is what the uploader remembers of the Household, for the status route. It
// is memory only: no settings file is read and the destination is not asked, so
// a page may poll it every second. A Household nothing is remembered of, which
// includes one with no off-site storage set, answers the zero value.
func (o *Offsite) Live(householdID uuid.UUID) OffsiteLive {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out OffsiteLive
	_, out.Running = o.running[householdID]
	if p := o.presses[householdID]; p != nil {
		out.Pending = p.pending
		if p.button != nil {
			b := *p.button
			out.Button = &b
		}
	}
	if d := o.dests[householdID]; d != nil {
		out.LastOffsiteAt = d.lastOffsite
		if d.failure != nil {
			f := *d.failure
			out.Failure = &f
		}
	}
	return out
}

// Press is a press of Take a Backup now that succeeded: created says it wrote a
// new Backup, e is the Backup the answer carries. With off-site storage set, it
// sets pending, clears the last button and records the press, all under the
// settings lock the uploader's runs read the settings under, and then asks the
// uploader to look. It is done before Take answers, so the page that reads the
// status next sees pending. A second press while pending re-arms it. With
// nothing set, or a settings file that cannot be read, there is nothing to wait
// for and the press is only the uploader's usual nudge.
func (o *Offsite) Press(householdID uuid.UUID, created bool, e Entry) {
	o.cfg.Lock()
	s, err := o.settings.Get(householdID.String())
	if err == nil && s.HasDestination() {
		o.mu.Lock()
		p := o.presses[householdID]
		if p == nil {
			p = &press{}
			o.presses[householdID] = p
		}
		if !p.pending {
			p.fresh, p.uploaded = map[string]struct{}{}, false
		}
		p.pending, p.button = true, nil
		p.armedAt = o.runSeq[householdID]
		if created {
			p.fresh[e.FileName()] = struct{}{}
		}
		o.mu.Unlock()
	}
	o.cfg.Unlock()
	o.Kick(householdID)
}

// finish ends a run: it leaves running and, if the run was one that answers the
// Household's press, answers it, in one step under mu, so that a reader never
// sees the run over and the press neither pending nor answered. It is deferred
// by the run, so a panic unwinding through it is a run that did not end clean.
func (o *Offsite) finish(householdID uuid.UUID, res *runResult) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.running, householdID)
	p := o.presses[householdID]
	if p == nil || !p.pending || res.n <= p.armedAt {
		return
	}
	// A destination replaced while the run worked is a run that was stopped, however
	// it ended: what it found is not the Household's destination any more.
	if !res.clean || res.failed || o.dests[householdID] != res.d {
		category := res.category
		if !res.failed {
			category = offsite.CategoryOther
		}
		o.answer(p, ButtonFailed, category)
		return
	}
	result := ButtonNothingNew
	if res.uploaded > 0 || p.uploaded {
		result = ButtonUploadedExisting
	}
	for name := range p.fresh {
		if _, ok := res.d.held[name]; ok {
			result = ButtonUploadedFresh
			break
		}
	}
	o.answer(p, result, "")
}

// answer sets the button and clears pending. The caller holds mu.
func (o *Offsite) answer(p *press, result ButtonResult, category offsite.Category) {
	p.button = &OffsiteButton{Result: result, Category: category, At: o.now()}
	p.pending = false
	p.fresh, p.uploaded = nil, false
}

// answerUnstarted settles a Household whose run could not start, and drops what
// was remembered of its destination. A pending press is answered: failed with
// category other when the settings cannot be read, and, when nothing is set any
// more, by forgetting the press (a Household with no off-site storage has no
// pending and no button). The caller holds cfg.
func (o *Offsite) answerUnstarted(householdID uuid.UUID, unreadable bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.dests, householdID)
	if !unreadable {
		// Nothing set: no pending and no button, answered or not (the blank status).
		delete(o.presses, householdID)
		return
	}
	if p := o.presses[householdID]; p != nil && p.pending {
		o.answer(p, ButtonFailed, offsite.CategoryOther)
	}
}

// forgetPress drops the Household's press for a removal, pending or answered: a
// Household with nothing set has the blank status, and a run Remove stopped finds
// no press to answer, so no failed button waits for a later setup (Uruni). The
// caller holds cfg.
func (o *Offsite) forgetPress(householdID uuid.UUID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.presses, householdID)
}

// settleOnNewDestination settles the press on a change of destination, as
// Uruni's adopt does: an answered press is dropped, since its button spoke of the
// old destination, and a pending one is answered failed with category other at
// once, since nothing it waited for will reach the new destination. The run that
// was to answer it then finds nothing pending. The caller holds cfg.
func (o *Offsite) settleOnNewDestination(householdID uuid.UUID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.presses[householdID]
	if p == nil {
		return
	}
	if p.pending {
		o.answer(p, ButtonFailed, offsite.CategoryOther)
		return
	}
	delete(o.presses, householdID)
}

// failPresses answers every pending press failed, for a pass that could not read
// the settings file at all.
func (o *Offsite) failPresses() {
	o.mu.Lock()
	defer o.mu.Unlock()
	clear(o.dests)
	for _, p := range o.presses {
		if p.pending {
			o.answer(p, ButtonFailed, offsite.CategoryOther)
		}
	}
}
