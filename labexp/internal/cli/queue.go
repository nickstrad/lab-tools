package cli

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/engine"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

func (c *command) prepareCampaign(args []string) (action, error) {
	opts := engine.CreateCampaignOpts{}
	slug := c.flags.String("slug", "", "explicit campaign slug")
	seeds := c.flags.Int64("seeds", 0, "number of seeds")
	continuous := c.flags.Bool("continuous", false, "continuously replenish the campaign")
	c.flags.Int64Var(&opts.TargetSeeds, "target-seeds", 0, "continuous campaign seed target")
	c.flags.DurationVar(&opts.Duration, "soak", 0, "soak duration")
	c.flags.IntVar(&opts.ChunkSize, "chunk", 0, "seeds per run")
	priority := c.flags.Int("priority", 0, "queue priority")
	if err := c.parse(args, 1, 1); err != nil {
		return nil, err
	}
	var err error
	if opts.RepoSlug, opts.ExpSlug, err = pair(c.positions[0]); err != nil {
		return nil, err
	}
	if *slug != "" {
		if opts.Slug, err = domain.ParseSlug(*slug); err != nil {
			return nil, err
		}
	}
	opts.SeedCount = explicitFlag(c.flags, "seeds", *seeds)
	opts.Priority = explicitFlag(c.flags, "priority", *priority)
	hasSoak := explicitFlag(c.flags, "soak", opts.Duration) != nil
	if opts.SeedCount != nil && (*seeds <= 0 || hasSoak || *continuous) ||
		hasSoak && (opts.Duration <= 0 || *continuous) {
		return nil, fmt.Errorf("choose one of --seeds with a positive count, --soak with a positive duration, or --continuous")
	}
	if opts.TargetSeeds < 0 || opts.TargetSeeds > 0 && !*continuous {
		return nil, fmt.Errorf("target-seeds must be nonnegative and requires --continuous")
	}
	if opts.ChunkSize < 0 || opts.Priority != nil && (*priority < 0 || *priority > domain.MaxPriority) {
		return nil, fmt.Errorf("chunk must be nonnegative and priority must be between 0 and %d", domain.MaxPriority)
	}
	switch {
	case *continuous:
		opts.GoalType = domain.GoalContinuous
	case opts.SeedCount != nil:
		opts.GoalType = domain.GoalSeedCount
	case hasSoak:
		opts.GoalType = domain.GoalDuration
	default:
		opts.GoalType = domain.GoalOnce
	}
	return func(ctx context.Context, e *engine.Engine) (any, error) {
		campaign, queue, err := e.CreateCampaign(ctx, opts)
		return map[string]any{"campaign": campaign, "queue": list(queue)}, err
	}, nil
}

func (c *command) prepareCampaignControl(name string, args []string) (action, error) {
	if name == "campaign list" {
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			rows, err := e.ListCampaigns(ctx, store.CampaignFilter{})
			return list(rows), err
		}, c.parse(args, 0, 0)
	}
	if err := c.parse(args, 1, 1); err != nil {
		return nil, err
	}
	slug, err := domain.ParseSlug(c.positions[0])
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, e *engine.Engine) (any, error) {
		switch name {
		case "campaign pause":
			return e.PauseCampaign(ctx, slug)
		case "campaign resume":
			return e.ResumeCampaign(ctx, slug)
		case "campaign cancel":
			campaign, canceled, err := e.CancelCampaign(ctx, slug)
			return map[string]any{"campaign": campaign, "canceled": canceled}, err
		default:
			return e.GetCampaign(ctx, slug)
		}
	}, nil
}

func (c *command) prepareQueue(name string, args []string) (action, error) {
	switch name {
	case "queue list":
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			rows, err := e.ListQueue(ctx, store.QueueFilter{})
			return list(rows), err
		}, c.parse(args, 0, 0)
	case "queue plan":
		if err := c.parseBudget(args); err != nil {
			return nil, err
		}
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			plan, err := e.PlanQueue(ctx, nil)
			plan.Selected = list(plan.Selected)
			plan.Deferred = list(plan.Deferred)
			plan.Unfittable = list(plan.Unfittable)
			return plan, err
		}, nil
	default:
		if err := c.parse(args, 1, 1); err != nil {
			return nil, err
		}
		id, err := positiveID(c.positions[0])
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			err := e.CancelQueueItem(ctx, id)
			return map[string]int64{"canceled": id}, err
		}, err
	}
}

func (c *command) parseBudget(args []string) error {
	cpu := c.flags.String("budget-cpu", "", "CPU budget in millicores, e.g. 2000m")
	mem := c.flags.String("budget-mem", "", "memory budget in MiB or GiB, e.g. 2Gi")
	if err := c.parse(args, 0, 0); err != nil {
		return err
	}
	if explicitFlag(c.flags, "budget-cpu", *cpu) != nil {
		value, err := positiveQuantity(strings.TrimSuffix(*cpu, "m"), 1)
		if err != nil {
			return fmt.Errorf("invalid CPU budget %q: %w", *cpu, err)
		}
		c.budget.CPUMillis = value
	}
	if explicitFlag(c.flags, "budget-mem", *mem) != nil {
		raw, unit := *mem, 1
		if prefix, ok := strings.CutSuffix(raw, "Gi"); ok {
			raw, unit = prefix, 1024
		} else {
			raw = strings.TrimSuffix(raw, "Mi")
		}
		value, err := positiveQuantity(raw, unit)
		if err != nil {
			return fmt.Errorf("invalid memory budget %q: %w", *mem, err)
		}
		c.budget.MemoryMB = value
	}
	return nil
}

func positiveQuantity(raw string, unit int) (int, error) {
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 || value > math.MaxInt/unit {
		return 0, fmt.Errorf("quantity must be positive and fit in an integer")
	}
	return value * unit, nil
}
