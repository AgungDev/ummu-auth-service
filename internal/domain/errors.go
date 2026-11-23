package domain

import "errors"

var ErrNotFound = errors.New("resource not found")
var ErrConflict = errors.New("resource conflict")
var ErrInvalidUsername = errors.New("username must contain 1-64 characters")
var ErrUsernameAlreadyExists = errors.New("username already exists")
