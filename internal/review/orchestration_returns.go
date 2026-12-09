package review

import (
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrReturnPending = errors.New("return_pending")

func (s *Store) PendingOrchestrationReturns() (entries []api.ReviewDelivery, err error) {
	err = s.read(func(d *document) error {
		for _, home := range d.Reviews {
			for _, reservation := range home.Deliveries {
				delivery := reservation.Delivery
				if exact := delivery.Input.Orchestration; exact != nil && exact.Return && !delivery.ReturnSettled && delivery.Task == nil {
					entries = append(entries, delivery)
				}
			}
		}
		return nil
	})
	return
}

func (s *Store) RecordOrchestrationReturn(handle, id, digest string) error {
	return s.editCollection(handle, nil, func(d *document, c *collection) error {
		entry := c.reservation(id)
		if entry == nil || entry.Delivery.Digest != digest || entry.Delivery.Input.Orchestration == nil || !entry.Delivery.Input.Orchestration.Return {
			return ErrStale
		}
		if !entry.Delivery.ReturnSettled {
			entry.Delivery.ReturnSettled = true
			d.changed(c)
		}
		return nil
	})
}

func (s *Store) RecordOrchestrationTask(handle, id, digest string, task api.OrchestrationSubject) error {
	return s.editCollection(handle, nil, func(d *document, c *collection) error {
		entry := c.reservation(id)
		if entry == nil || entry.Delivery.Digest != digest || task.Kind() != "task" || !task.Valid() {
			return ErrStale
		}
		if prior := entry.Delivery.Task; prior != nil {
			if *prior != task {
				return ErrStale
			}
			return nil
		}
		entry.Delivery.Task = &task
		d.changed(c)
		return nil
	})
}
