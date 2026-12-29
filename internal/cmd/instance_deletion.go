package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	sdk "github.com/mvdatacenter/mvdata-sdk-go/mvdata"
)

const instanceDeleteWaitTimeout = 65 * time.Minute

var (
	instanceDeletePollInitial = 2 * time.Second
	instanceDeletePollMax     = 30 * time.Second
)

func deleteInstance(ctx context.Context, client *sdk.Client, name string, wait bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := client.DeleteInstance(ctx, name); err != nil {
		return fmt.Errorf("deleting instance: %w", err)
	}
	if !wait {
		return nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, instanceDeleteWaitTimeout)
	defer cancel()
	return waitForInstanceDeleted(waitCtx, client, name, instanceDeletePollInitial, instanceDeletePollMax)
}

func waitInstanceDeleteTimeoutError(name, lastStatus string, err error) error {
	if lastStatus != "" {
		return fmt.Errorf("waiting for instance %q to be deleted (last status %q): %w", name, lastStatus, err)
	}
	return fmt.Errorf("waiting for instance %q to be deleted: %w", name, err)
}

func waitForInstanceDeleted(ctx context.Context, client *sdk.Client, name string, initialDelay, maxDelay time.Duration) error {
	delay := initialDelay
	if delay <= 0 {
		delay = 2 * time.Second
	}
	if maxDelay < delay {
		maxDelay = delay
	}

	var lastStatus string
	for {
		instance, err := client.GetInstance(ctx, name)
		if err != nil {
			var nfe *sdk.NotFoundError
			if errors.As(err, &nfe) {
				return nil
			}
			if ctx.Err() != nil {
				return waitInstanceDeleteTimeoutError(name, lastStatus, ctx.Err())
			}
			return fmt.Errorf("checking whether instance %q is deleted: %w", name, err)
		}
		lastStatus = instance.Status

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return waitInstanceDeleteTimeoutError(name, lastStatus, ctx.Err())
		case <-timer.C:
		}

		delay *= 2
		if delay > maxDelay {
			delay = maxDelay
		}
	}
}
