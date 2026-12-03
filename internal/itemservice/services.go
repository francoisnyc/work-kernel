package itemservice

// Services (Ask a person, step 4). A service, service:<id>, acts as itself
// and is closed by default. The rules on what it reads (only the Items it
// created) and on which fields it writes and moves it makes are package
// policy's (ServiceCondition, Project, MayWriteField, MayTransition); this
// file holds the item service's own refusals: what a service never does,
// whatever a Type says.

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// refuseService refuses a write a service never makes (a link, a
// migration, a change of readers or placement): ErrForbidden on an Item it
// sees, ErrNotFound on one it does not, so the refusal never tells that a
// hidden Item exists. nil for anyone else.
func (k *Service) refuseService(ctx context.Context, p item.Principal, id uuid.UUID, what string) error {
	if policy.ServiceOf(p) == "" {
		return nil
	}
	if _, _, err := k.visibleItem(ctx, p, id); err != nil {
		return err
	}
	return fmt.Errorf("%w: a service %s", ErrForbidden, what)
}

// checkServiceCreate holds a service's create to the Types that name it
// (services), with no readers of its own. nil for anyone else.
func checkServiceCreate(req CreateRequest, ty *typedef.Type) error {
	svc := policy.ServiceOf(req.Principal)
	switch {
	case svc == "":
		return nil
	case !ty.CreatableBy(svc):
		return fmt.Errorf("%w: %s v%d does not name %s in services", ErrForbidden, ty.ID, ty.Version, svc)
	case req.Narrow != nil:
		return fmt.Errorf("%w: a service sets no readers", ErrForbidden)
	}
	return nil
}
