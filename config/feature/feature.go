package feature

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
)

type Feature[T comparable] struct {
	mu    sync.RWMutex
	ID    IdType
	value T

	parse            func(string) (T, error)
	validators       []func(T) error
	onchangeHandlers []func(T)
}

func (f *Feature[T]) GetID() IdType {
	return f.ID
}

func (f *Feature[T]) AddOnChangeHandler(handler func(T), handlers ...func(T)) *Feature[T] {
	f.mu.Lock()
	f.onchangeHandlers = append(f.onchangeHandlers, handler)
	f.onchangeHandlers = append(f.onchangeHandlers, handlers...)
	f.mu.Unlock()

	return f
}

func (f *Feature[T]) SetValidator(validate func(T) error) *Feature[T] {
	f.mu.Lock()
	f.validators = append(f.validators, validate)
	f.mu.Unlock()

	return f
}

// Get returns feature value
func (f *Feature[T]) Get() T {
	f.mu.RLock()
	defer f.mu.RUnlock()

	return f.value
}

func (f *Feature[T]) validate(value T) error {
	f.mu.RLock()
	validators := slices.Clone(f.validators)
	f.mu.RUnlock()
	if len(validators) == 0 {
		return nil
	}
	for _, v := range validators {
		if err := v(value); err != nil {
			return err
		}
	}

	return nil
}

func (f *Feature[T]) Validate(value string) error {
	val, err := f.parse(value)
	if err != nil {
		return err
	}

	return f.validate(val)
}

func (f *Feature[T]) Set(value T) error {
	if f.Get() == value {
		return nil
	}
	if err := f.validate(value); err != nil {
		return fmt.Errorf("not valid feature value: %w", err)
	}
	f.mu.Lock()
	if f.value == value {
		f.mu.Unlock()

		return nil
	}
	f.value = value
	handlers := slices.Clone(f.onchangeHandlers)
	f.mu.Unlock()
	for _, handler := range handlers {
		handler(value)
	}

	return nil
}

func (f *Feature[T]) SetFromString(value string) error {
	val, err := f.parse(value)
	if err != nil {
		return err
	}

	return f.Set(val)
}

func (f *Feature[T]) String() string {
	return fmt.Sprintf("%v", f.Get())
}

func (f *Feature[T]) MarshalJSON() ([]byte, error) {
	return json.Marshal(f.Get())
}
