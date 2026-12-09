package errorutil

import (
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/google/go-cmp/cmp"
)

// Convert compares the error and maps it to a appropriate connect.Error
// if there is no backend-specific wrapped error given to this function, it will just return an internal error.
// if there are multiple errors wrapped this function only cares about the first found error in the error tree.
func Convert(err error) *connect.Error {
	// Ipam or other connect errors
	if connectErr, ok := errors.AsType[*connect.Error](err); ok {
		// when the connect error is wrapped deeper a tree, connect.Error() calls the string function on
		// the error and adds things like "internal: ..."
		// so we replace the wrapped error message with the direct message
		cleaned := strings.Replace(err.Error(), connectErr.Error(), connectErr.Message(), 1)
		return connect.NewError(connectErr.Code(), cleaned).WithCause(err)
	}

	return connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
}

func IsNotFound(err error) bool {
	connectErr := Convert(err)
	return connectErr.Code() == connect.CodeNotFound
}

func IsConflict(err error) bool {
	connectErr := Convert(err)
	return connectErr.Code() == connect.CodeAlreadyExists
}

func IsInternal(err error) bool {
	connectErr := Convert(err)
	return connectErr.Code() == connect.CodeInternal
}

func IsInvalidArgument(err error) bool {
	connectErr := Convert(err)
	return connectErr.Code() == connect.CodeInvalidArgument
}

func IsFailedPrecondition(err error) bool {
	connectErr := Convert(err)
	return connectErr.Code() == connect.CodeFailedPrecondition
}

// NotFound creates a new notfound error with a given error message.
func NotFound(format string, args ...any) error {
	return newError(connect.CodeNotFound, format, args...)
}

// Conflict creates a new conflict error with a given error message.
func Conflict(format string, args ...any) error {
	return newError(connect.CodeAlreadyExists, format, args...)
}

// Internal creates a new Internal error with a given error message and the original error.
func Internal(format string, args ...any) error {
	return newError(connect.CodeInternal, format, args...)
}

// InvalidArgument creates a new InvalidArgument error with a given error message and the original error.
func InvalidArgument(format string, args ...any) error {
	return newError(connect.CodeInvalidArgument, format, args...)
}

// FailedPrecondition creates a new FailedPrecondition error with a given error message and the original error.
func FailedPrecondition(format string, args ...any) error {
	return newError(connect.CodeFailedPrecondition, format, args...)
}

// newError creates a connect.Error with the formatted message. Errors wrapped
// with %w are attached as cause, so errors.Is and errors.As still reach them.
func newError(code connect.Code, format string, args ...any) *connect.Error {
	err := fmt.Errorf(format, args...)
	connectErr := connect.NewError(code, err.Error())

	switch err.(type) {
	case interface{ Unwrap() error }, interface{ Unwrap() []error }:
		return connectErr.WithCause(err)
	default:
		return connectErr
	}
}

// ConnectErrorComparer compares errors by the code and message of the wrapped
// connect.Error. connect/v2's client wraps the received error with errors.Join
// and the compared errors usually have differing concrete types, so go-cmp
// would otherwise compare them as unrelated values.
func ConnectErrorComparer() cmp.Option {
	return cmp.FilterValues(
		func(x, y any) bool {
			_, xok := x.(error)
			_, yok := y.(error)
			return xok && yok
		},
		cmp.Comparer(func(x, y any) bool {
			xerr := x.(error)
			yerr := y.(error)

			xconnect, xok := errors.AsType[*connect.Error](xerr)
			yconnect, yok := errors.AsType[*connect.Error](yerr)
			if !xok || !yok {
				return errors.Is(xerr, yerr) || errors.Is(yerr, xerr)
			}

			return xconnect.Code() == yconnect.Code() && xconnect.Message() == yconnect.Message()
		}),
	)
}
