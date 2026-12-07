package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrImageHelper = errors.New("image preparation helper unavailable")
var ErrReattachImage = errors.New("codex needs a verified still image · reattach the original as a file")

type ImageFacts struct {
	MediaType                          string `json:"mediaType"`
	Width, Height, Frames, Orientation int
}

// ReadImageFacts inspects the open selection, even if its old path now names
// a different file. Both shipped Unix helpers accept a seekable file descriptor.
func ReadImageFacts(ctx context.Context, helper string, source *os.File) (ImageFacts, error) {
	cmd := exec.CommandContext(ctx, helper, "--metadata", "/dev/fd/3")
	cmd.ExtraFiles = []*os.File{source}
	out, err := imageResult(ctx, cmd)
	if out == nil {
		return ImageFacts{}, err
	}
	var facts ImageFacts
	if json.Unmarshal(out, &facts) != nil || facts.MediaType == "" || facts.Width <= 0 ||
		facts.Height <= 0 || facts.Frames <= 0 || facts.Orientation < 1 || facts.Orientation > 8 {
		return ImageFacts{}, fmt.Errorf("%w: invalid inspection result", ErrImageHelper)
	}
	return facts, nil
}

func RunImagePrepare(ctx context.Context, helper string, args ...string) ([]byte, error) {
	return imageResult(ctx, exec.CommandContext(ctx, helper, args...))
}

// A data refusal can use an offered original-file route. A missing helper or
// failed write must keep the selection pending before provider delivery.
func imageResult(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	out, err := cmd.Output()
	if err == nil && len(out) > 0 {
		return out, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 65 {
		return nil, nil
	}
	if err == nil {
		return nil, fmt.Errorf("%w: empty inspection result", ErrImageHelper)
	}
	return nil, fmt.Errorf("%w: %w", ErrImageHelper, err)
}

// A saved visual can predate the animation flag. An omitted flag alone cannot
// establish whether a native visual input that flattens frames is appropriate.
func NeedsStillImage(provider string, part api.ReviewAttachment) bool {
	if !strings.EqualFold(provider, "Codex") || part.Kind != "image" || part.Animated {
		return false
	}
	return part.MediaType == "image/gif" || part.MediaType == "image/png" || part.MediaType == "image/webp"
}

func VerifyStillImage(ctx context.Context, helper string, source *os.File, part api.ReviewAttachment) error {
	facts, err := ReadImageFacts(ctx, helper, source)
	if err != nil || facts.MediaType != part.MediaType || facts.Frames != 1 {
		return ErrReattachImage
	}
	return nil
}
