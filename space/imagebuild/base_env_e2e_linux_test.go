//go:build linux

package imagebuild

import (
	"slices"
	"strings"
	"testing"
)

func TestBuild_InstructionsExpandTheBaseImageEnv(t *testing.T) {
	cache := instructionsCache(t)
	img := buildForTest(t, cache, `FROM `+alpineECR+` AS base
ENV APP_UID=1654 APP_DIR=/srv/base
RUN adduser -D -u 1654 app

FROM base
ARG APP_UID=9
ENV PATH=/opt/extra:$PATH
WORKDIR $APP_DIR
USER $APP_UID
RUN echo "$(pwd) $(id -u)" > /home/app/whoami
`)
	cfg := img.config.Config
	if cfg.User != "1654" {
		t.Errorf("USER $APP_UID = %q, want 1654 (the base image ENV, which an ARG of the same name does not override)", cfg.User)
	}
	if cfg.WorkingDir != "/srv/base" {
		t.Errorf("WORKDIR $APP_DIR = %q, want /srv/base", cfg.WorkingDir)
	}
	i := slices.IndexFunc(cfg.Env, func(e string) bool { return strings.HasPrefix(e, "PATH=") })
	if i < 0 || !strings.HasPrefix(cfg.Env[i], "PATH=/opt/extra:/usr/local/sbin:") {
		t.Errorf("ENV PATH=/opt/extra:$PATH lost the base PATH: %v", cfg.Env)
	}
	if got := img.layer["/home/app/whoami"]; got.Sum != sum("/srv/base 1654\n") {
		t.Errorf("RUN did not run in $APP_DIR as $APP_UID: %+v", got)
	}
}
