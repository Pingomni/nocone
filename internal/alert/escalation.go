package alert

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// An escalation policy is a chain of steps for an alert nobody acknowledges: after ten minutes tell
// these channels, after thirty those. Each step is sent once; after the last, its channels can be
// told again at an interval. Acknowledging, silencing or resolving the alert stops the chain. A
// channel still applies its own lowest severity and on-call hours.

const maxEscalationSteps = 8

// EscalationStep is one link of the chain.
type EscalationStep struct {
	// AfterS is how long after the alert fired, unacknowledged, the step is sent.
	AfterS     int      `json:"after_s"`
	ChannelIDs []string `json:"channel_ids"`
	// ChannelNames is filled in for display.
	ChannelNames []string `json:"channel_names,omitempty"`
}

// EscalationPolicy is a chain rules can share.
type EscalationPolicy struct {
	ID      string           `json:"id"`
	Name    string           `json:"name"`
	Steps   []EscalationStep `json:"steps"`
	RepeatS int              `json:"repeat_s"`
	// Rules is how many rules use it.
	Rules int `json:"rules"`
}

func (p *EscalationPolicy) validate(ctx context.Context, tx pgx.Tx) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len(p.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	if len(p.Steps) == 0 || len(p.Steps) > maxEscalationSteps {
		return auth.FormError("Add between 1 and 8 steps.")
	}
	if p.RepeatS != 0 && (p.RepeatS < 300 || p.RepeatS > 604800) {
		return auth.FormError("Repeating must be off, or between 5 minutes and 7 days.")
	}
	last := 0
	for i := range p.Steps {
		step := &p.Steps[i]
		step.ChannelNames = nil
		if step.AfterS < 60 || step.AfterS > 604800 {
			return auth.FormError("Each step must come between 1 minute and 7 days after the alert.")
		}
		if step.AfterS <= last {
			return auth.FormError("Each step must come later than the one before it.")
		}
		last = step.AfterS
		step.ChannelIDs = slices.Compact(slices.Sorted(slices.Values(step.ChannelIDs)))
		if len(step.ChannelIDs) == 0 || len(step.ChannelIDs) > 20 {
			return auth.FormError("Choose between 1 and 20 channels for each step.")
		}
		var known int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notification_channels WHERE id::text = ANY($1::text[])`, step.ChannelIDs).Scan(&known); err != nil {
			return err
		}
		if known != len(step.ChannelIDs) {
			return auth.FormError("A step names a channel that doesn't exist.")
		}
	}
	return nil
}

// EscalationPolicies lists a tenant's policies, with the names of their channels.
func (s *Store) EscalationPolicies(ctx context.Context, tenantID string) ([]EscalationPolicy, error) {
	out := []EscalationPolicy{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.id::text, p.name, p.steps, p.repeat_s, (SELECT count(*) FROM alert_rules r WHERE r.escalation_policy_id = p.id)
			FROM escalation_policies p ORDER BY p.name`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var p EscalationPolicy
			if err := rows.Scan(&p.ID, &p.Name, &p.Steps, &p.RepeatS, &p.Rules); err != nil {
				rows.Close()
				return err
			}
			out = append(out, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		names := map[string]string{}
		crows, err := tx.Query(ctx, `SELECT id::text, name FROM notification_channels`)
		if err != nil {
			return err
		}
		defer crows.Close()
		for crows.Next() {
			var id, name string
			if err := crows.Scan(&id, &name); err != nil {
				return err
			}
			names[id] = name
		}
		for i := range out {
			for j := range out[i].Steps {
				step := &out[i].Steps[j]
				step.ChannelNames = []string{}
				for _, id := range step.ChannelIDs {
					if name, ok := names[id]; ok {
						step.ChannelNames = append(step.ChannelNames, name)
					}
				}
			}
		}
		return crows.Err()
	})
	return out, err
}

func duplicateName(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// SaveEscalationPolicy creates a policy, or changes the one with id.
func (s *Store) SaveEscalationPolicy(ctx context.Context, user auth.User, ip, id string, p EscalationPolicy) (string, error) {
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := p.validate(ctx, tx); err != nil {
			return err
		}
		action := "escalation_policy.create"
		var err error
		if id == "" {
			err = tx.QueryRow(ctx, `INSERT INTO escalation_policies (tenant_id, name, steps, repeat_s) VALUES ($1, $2, $3, $4) RETURNING id::text`,
				user.TenantID, p.Name, p.Steps, p.RepeatS).Scan(&id)
		} else {
			action = "escalation_policy.update"
			var tag pgconn.CommandTag
			tag, err = tx.Exec(ctx, `UPDATE escalation_policies SET name = $2, steps = $3, repeat_s = $4 WHERE id = $1`, id, p.Name, p.Steps, p.RepeatS)
			if err == nil && tag.RowsAffected() == 0 {
				return ErrNotFound
			}
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, action, p.Name, ip, map[string]any{"steps": p.Steps, "repeat_s": p.RepeatS})
	})
	if duplicateName(err) {
		return "", auth.FormError("Another policy already has that name.")
	}
	return id, err
}

// DeleteEscalationPolicy removes a policy. Rules that used it stop escalating.
func (s *Store) DeleteEscalationPolicy(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM escalation_policies WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "escalation_policy.delete", name, ip, nil)
	})
}

// escalate walks an unacknowledged firing alert along its rule's policy: every step that has come
// due and not been sent is sent, and after the last one its channels are told again at the
// policy's interval.
func escalate(ctx context.Context, tx pgx.Tx, r rule, alertID string, done int, fired, lastEscalated *time.Time, now time.Time) error {
	if fired == nil || len(r.steps) == 0 {
		return nil
	}
	waited := now.Sub(*fired)
	sent := done
	for sent < len(r.steps) && waited >= time.Duration(r.steps[sent].AfterS)*time.Second {
		if err := enqueueStep(ctx, tx, r, alertID, r.steps[sent]); err != nil {
			return err
		}
		sent++
	}
	if sent == done && done >= len(r.steps) && r.repeatS > 0 && lastEscalated != nil && now.Sub(*lastEscalated) >= time.Duration(r.repeatS)*time.Second {
		if err := enqueueStep(ctx, tx, r, alertID, r.steps[len(r.steps)-1]); err != nil {
			return err
		}
	} else if sent == done {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE alerts SET escalation_step = $2, last_escalated_at = $3 WHERE id = $1`, alertID, sent, now)
	return err
}

func enqueueStep(ctx context.Context, tx pgx.Tx, r rule, alertID string, step EscalationStep) error {
	if len(step.ChannelIDs) == 0 {
		return nil // an empty list would mean every channel
	}
	to := r
	to.channelIDs = step.ChannelIDs
	return enqueue(ctx, tx, to, alertID, "escalated")
}
