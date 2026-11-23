package usecases

import (
	"context"
	"errors"
	"strings"
	"testing"

	"auth_service/internal/domain"
	"auth_service/internal/domain/dto"
	"auth_service/internal/repositories"
	"github.com/google/uuid"
)

type usernameRepositoryStub struct {
	repositories.UserRepositoryInterface
	existingUser *domain.User
	updatedUser  *domain.User
}

func (r *usernameRepositoryStub) FindByUsername(_ context.Context, username string) (*domain.User, error) {
	if r.existingUser == nil || r.existingUser.Username != username {
		return nil, nil
	}
	user := *r.existingUser
	return &user, nil
}

func (r *usernameRepositoryStub) Update(_ context.Context, _ uuid.UUID, user *domain.User) error {
	copy := *user
	r.updatedUser = &copy
	return nil
}

func TestCheckUsernameAvailability(t *testing.T) {
	repo := &usernameRepositoryStub{existingUser: &domain.User{Username: "taken"}}
	usecase := NewUserUsecase(repo, nil)

	available, err := usecase.CheckUsername(context.Background(), "free")
	if err != nil {
		t.Fatalf("CheckUsername() error = %v", err)
	}
	if !available {
		t.Fatal("CheckUsername() = false, want available")
	}

	available, err = usecase.CheckUsername(context.Background(), "taken")
	if err != nil {
		t.Fatalf("CheckUsername() error = %v", err)
	}
	if available {
		t.Fatal("CheckUsername() = true, want unavailable")
	}
}

func TestCheckUsernameRejectsInvalidInput(t *testing.T) {
	usecase := NewUserUsecase(&usernameRepositoryStub{}, nil)
	for _, username := range []string{"", "   ", strings.Repeat("a", 65)} {
		if _, err := usecase.CheckUsername(context.Background(), username); !errors.Is(err, domain.ErrInvalidUsername) {
			t.Errorf("CheckUsername(%q) error = %v, want ErrInvalidUsername", username, err)
		}
	}
}

func TestUpdateUsernameRejectsAnotherUsersUsername(t *testing.T) {
	targetID := uuid.New()
	repo := &usernameRepositoryStub{existingUser: &domain.User{
		ID: uuid.New(), Username: "taken",
	}}
	usecase := NewUserUsecase(repo, nil)
	username := "taken"

	err := usecase.Update(context.Background(), targetID, dto.UserUpdateRequest{Username: &username})
	if !errors.Is(err, domain.ErrUsernameAlreadyExists) {
		t.Fatalf("Update() error = %v, want ErrUsernameAlreadyExists", err)
	}
	if repo.updatedUser != nil {
		t.Fatal("repository Update() called for a duplicate username")
	}
}

func TestUpdateUsernameAllowsCurrentUsername(t *testing.T) {
	userID := uuid.New()
	repo := &usernameRepositoryStub{existingUser: &domain.User{ID: userID, Username: "same"}}
	usecase := NewUserUsecase(repo, nil)
	username := "same"

	if err := usecase.Update(context.Background(), userID, dto.UserUpdateRequest{Username: &username}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if repo.updatedUser == nil || repo.updatedUser.Username != "same" {
		t.Fatalf("updated user = %+v, want username same", repo.updatedUser)
	}
}
