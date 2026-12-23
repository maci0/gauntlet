// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/prompt"
)

// discover is a thin test helper around prompt.Discover.
func discover(t *testing.T, dir string) prompt.Set {
	t.Helper()
	set, _, err := prompt.Discover(context.Background(), dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// suggestHome points the journal at an empty tree, so a test judges the files
// in front of it and never the machine's own run history.
func suggestHome(t *testing.T) {
	t.Helper()
	t.Setenv("GAUNTLET_HOME", t.TempDir())
}

// frozenClock is the instant the suggester's churn window is measured back
// from. Fixed rather than wall time so a test judges the tree in front of it
// and not the date it happens to run on: a commit made "now" is inside any
// 90-day window, and one made long ago is outside any.
var frozenClock = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// pickedNames is the exact names a suggestion list holds, in order. A
// bool-only check passes a rule that fires for the wrong subject, fires
// twice, or asks for the wrong number of passes, so cases that name one
// review assert this instead.
func pickedNames(got []prompt.Suggestion) []string {
	names := make([]string, len(got))
	for i, s := range got {
		names[i] = s.Name
	}
	return names
}

// reviews is Reviews for the cases that are not about its error: the
// history read is expected to succeed, so an error fails the test rather than
// passing unnoticed.
func reviews(t *testing.T, dir string, pool []string, set prompt.Set) []prompt.Suggestion {
	t.Helper()
	picked, err := Reviews(dir, pool, set, func() time.Time { return frozenClock })
	if err != nil {
		t.Fatalf("Reviews(%s): %v", dir, err)
	}
	return picked
}

// reasonOf returns the Reason of the named review in got, or "" when absent.
func reasonOf(got []prompt.Suggestion, name string) string {
	for _, s := range got {
		if s.Name == name {
			return s.Reason
		}
	}
	return ""
}

// TestReviewsRefusesANilClock pins the refusal beside the frozen-clock rule:
// a nil clock once read wall time, so a caller that forgot the run's clock
// got churn judged against the calendar, a verdict that changed with the
// date on the same tree. Refusing it keeps that verdict from passing as a
// suggestion at all.
func TestReviewsRefusesANilClock(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	got, err := Reviews(dir, []string{"sec-review"}, prompt.Set{}, nil)
	if err == nil {
		t.Fatalf("Reviews with a nil clock = %v, nil error; want a refusal (a wall-clock verdict decides nothing about the tree)", got)
	}
	if got != nil {
		t.Fatalf("Reviews with a nil clock picked %v beside the error; want no picks", got)
	}
	if !strings.Contains(err.Error(), "needs the run's clock") {
		t.Fatalf("error %q does not name the missing clock", err)
	}
}

// tree writes a set of files, creating the directories they need. A file may
// carry content as "path\x00body"; without one it gets a byte.
func tree(t *testing.T, files ...string) string {
	t.Helper()
	suggestHome(t)
	dir := t.TempDir()
	for _, f := range files {
		f, body, ok := strings.Cut(f, "\x00")
		if !ok {
			body = "x\n"
		}
		path := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The heuristic suggester proposes what the files justify, and nothing else:
// proposing everything would be the same as proposing nothing.
func TestFastSuggestFollowsTheFiles(t *testing.T) {
	pool := []string{
		"code-review", "sec-review", "container-review", "db-review",
		"ux-review", "test-review", "i18n-review", "mobile-review", "pkg-review",
	}
	cases := []struct {
		name    string
		files   []string
		want    []string
		notWant []string
	}{
		{
			name:    "a Go service with tests and a Dockerfile",
			files:   []string{"main.go", "main_test.go", "Dockerfile"},
			want:    []string{"code-review", "sec-review", "test-review", "pkg-review"},
			notWant: []string{"ux-review", "mobile-review", "db-review", "container-review"},
		},
		{
			name:    "a web frontend",
			files:   []string{"src/app.tsx", "src/app.css", "index.html"},
			want:    []string{"ux-review", "code-review"},
			notWant: []string{"container-review", "db-review"},
		},
		{
			name:    "migrations and queries",
			files:   []string{"db/migrations/001_init.sql"},
			want:    []string{"db-review"},
			notWant: []string{"ux-review"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := map[string]bool{}
			for _, s := range reviews(t, tree(t, c.files...), pool, prompt.Set{}) {
				got[s.Name] = true
				if s.Reason == "" {
					t.Fatalf("%s was proposed with no evidence", s.Name)
				}
			}
			for _, want := range c.want {
				if !got[want] {
					t.Errorf("%s was not proposed for %v", want, c.files)
				}
			}
			for _, no := range c.notWant {
				if got[no] {
					t.Errorf("%s was proposed for %v with nothing to justify it", no, c.files)
				}
			}
		})
	}
}

func TestFastSuggestPerceivedPerformance(t *testing.T) {
	const response, prefetch = "responsiveness-review", "prefetch-review"
	pool := []string{response, prefetch}
	for _, tc := range []struct {
		name        string
		files, want []string
	}{
		{"terminal", []string{"app.rs\x00use ratatui::Frame;"}, []string{response}},
		{"unrelated download", []string{"app.rs\x00use ratatui::Frame;", "release.sh\x00curl -O \"$url\""}, []string{response}},
		{"test HTTP request", []string{"App.tsx", "metrics_test.go\x00http.Get(url)"}, []string{response}},
		{"router mock", []string{"main.ts", "routes.test.ts\x00import 'vue-router'\nrouter.prefetch('/next')"}, nil},
		{"test alongside real load", []string{"App.tsx", "a.test.js\x00fetch('/mock')", "b.js\x00fetch('/items')"}, pool},
		{"desktop", []string{"Views/Main.qml"}, []string{response}},
		{"game input", []string{"input.cpp\x00SDL_PollEvent(&event);"}, []string{response}},
		{"android", []string{"Main.kt\x00import androidx.compose.runtime.Composable"}, []string{response}},
		{"flutter", []string{"main.dart\x00import 'package:flutter/material.dart';"}, []string{response}},
		{"DOM", []string{"app.js\x00document.querySelector('button')"}, []string{response}},
		{"keyboard", []string{"editor.js\x00document.addEventListener('keydown', handleKey)"}, []string{response}},
		{"component and cache", []string{"Feed.vue", "store.ts\x00indexedDB.open('items')"}, pool},
		{"app data", []string{"App.tsx", "api.ts\x00fetch('/items')"}, pool},
		{"navigation", []string{"routes.js\x00import { Link } from 'react-router-dom'"}, pool},
		{"client query", []string{"feed.js\x00import { useQuery } from '@tanstack/react-query'"}, pool},
		{"native list", []string{"List.swift\x00import UIKit\nclass Feed: UICollectionViewDataSourcePrefetching {}"}, pool},
		{"explicit prediction", []string{"cache.ts\x00client.prefetchQuery(options)"}, []string{prefetch}},
		{"unrelated CLI", []string{"cli.py\x00import argparse\nrequests.get(url)\ncache.get(key)"}, nil},
		{"headless", []string{"api.ts\x00fetch(url)", "cache.py\x00import redis"}, nil},
		{"CPU lookahead", []string{"loop.c\x00int prefetchDistance = 8;"}, nil},
		{"markup only", []string{"index.html", "site.css"}, nil},
		{"dependencies only", []string{"package.json\x00{\"dependencies\":{\"react-router\":\"1\",\"@tanstack/react-query\":\"1\"}}"}, nil},
		{"fixture", []string{"main.go", "fixtures/Feed.tsx\x00router.prefetch('/profile')"}, nil},
		{"identifier boundaries", []string{"util.ts\x00notPrefetchQuery(opts); oldNavigationStack()"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := reviews(t, tree(t, tc.files...), pool, prompt.Set{})
			if !slices.Equal(pickedNames(got), tc.want) {
				t.Fatalf("suggested %+v, want %v", got, tc.want)
			}
		})
	}

	dir := tree(t, "App.tsx\x00useQuery(opts)\nclient.prefetchQuery(opts)")
	got := reviews(t, dir, []string{prefetch}, prompt.Set{})
	if len(got) != 1 || got[0].Name != prefetch || got[0].Weight != 2 ||
		!namesReason(got[0].Reason, "explicit client prefetching") || !namesReason(got[0].Reason, "client data loading in an interactive app") {
		t.Fatalf("combined evidence in restricted pool = %+v", got)
	}
}

// Only reviews in the pool are proposed: --exclude and a project's own prompt
// set decide what exists, and the suggester does not get to widen that.
func TestFastSuggestStaysInThePool(t *testing.T) {
	dir := tree(t, "main.go", "Dockerfile")
	var names []string
	for _, s := range reviews(t, dir, []string{"code-review"}, prompt.Set{}) {
		if s.Name != "code-review" {
			t.Fatalf("%s is outside the pool", s.Name)
		}
		names = append(names, s.Name)
	}
	// The loop above also passes when Reviews returns nothing at all, so
	// the pool check needs a positive control: this tree is a Go program, and
	// code-review is in the pool.
	if len(names) != 1 {
		t.Fatalf("a Go tree proposed %v, want exactly code-review", names)
	}
}

func TestFastSuggestDDDNeedsDomainImplementation(t *testing.T) {
	cases := []struct {
		name, file, body string
		want             bool
	}{
		{"Java aggregate", "Order.java", "class Order extends AggregateRoot { void approve() {} }", true},
		{"aggregate without root suffix", "order.ts", "export class Order extends Aggregate<OrderId> {}", true},
		{"tactical file convention", "money.value-object.ts", "export class Money { readonly amount: number; }", true},
		{"CSharp value object", "Money.cs", "public record Money : ValueObject { public decimal Amount; }", true},
		{"Python domain event", "events.py", "class OrderApproved(DomainEvent):\n    pass\n", true},
		{"TypeScript bounded context", "sales.ts", "export class SalesBoundedContext {}", true},
		{"Go ledger without DDD names", "ledger.go", "package ledger\ntype Account struct { Balance int }\nfunc (a *Account) Withdraw(n int) error { if n > a.Balance { return ErrInsufficient } ; a.Balance -= n; return nil }", true},
		{"functional domain", "checkout.ts", "export const approveOrder = (order: Order) => { if (order.status !== Status.Pending) throw new Error(); return { ...order, status: Status.Approved }; };", true},
		{"Rust domain behavior", "wallet.rs", "pub fn debit(wallet: Wallet, n: i64) { if wallet.balance < n { panic!(); } }", true},
		{"Rust behind an odd number of lifetimes", "wallet.rs", "impl<'a> Ledger { }\npub fn debit(wallet: Wallet, n: i64) { if wallet.balance < n { panic!(); } }", true},
		{"domain validation", "src/domain/email.py", "class Email:\n    def validate(self):\n        if not self.valid: raise InvalidEmail()\n", true},
		{"unfamiliar domain vocabulary", "domain/lending.py", "class Patron:\n    def borrow(self, book):\n        if self.status == SUSPENDED: raise BorrowingForbidden()\n        self.loans.append(book)\n", true},
		{"domain aggregate annotation", "lending/Patron.java", "@Aggregate\nclass Patron { }", true},
		{"business rule contract", "rules.cs", "public interface IBusinessRule { bool IsBroken(); }", true},
		{"constrained value constructor", "money.go", "package finance\ntype Money struct { Cents int }\nfunc NewMoney(cents int) (Money, error) { if cents < 0 { return Money{}, ErrNegative }; return Money{cents}, nil }", true},
		{"unrelated constructor", "client.go", "package client\ntype Order struct { ID int }\nfunc NewClient() *Client { if configured { return cached }; return nil }", false},
		{"rendering quantities", "viewport.ts", "const quantity = points.length; export function newViewport() { if (quantity > 0) return buildView(); }", false},
		{"plain CRUD", "src/domain/customer.py", "class CustomerRepository:\n    def get(self, id):\n        if id is None: return None\n        return self.db.find(id)\n", false},
		{"DNS domain", "src/domain/dns.go", "package domain\nfunc Lookup(host string) string { if host == \"\" { return \"\" }; return host }", false},
		{"a repository name", "user_repository.ts", "export class UserRepository { save(user: User) { return this.db.insert(user); } }", false},
		{"a state machine alone", "process.py", "class Process:\n    def transition(self):\n        if self.state == STOPPED: self.state = RUNNING\n", false},
		{"numerical aggregation", "stats.py", "def aggregate(values):\n    if not values: return 0\n    return sum(values)\n", false},
		{"a data transfer object", "order.ts", "export interface Order { id: string; status: string; }", false},
		{"similar identifier fragments", "billing.py", "class Billing:\n    def fields(self):\n        if self.account: return self.credits + self.settled\n", false},
		{"capability strings with code", "request.ts", "class Request { send() { const grant_type = 'account'; if (grant_type) return grant_type; } }", false},
		{"quoted examples", "main.ts", "/* class AggregateRoot {} */\nexport const sample = `class ValueObject {}`;\nexport const message = 'class DomainEvent {}';\n", false},
		{"Python docstring", "main.py", "\"\"\"class AggregateRoot:\n    pass\n\"\"\"\nclass Example: pass\n", false},
		{"test only", "OrderTest.java", "class OrderTest extends AggregateRoot {}", false},
		{"nested fixture", "testdata/domain/order.go", "package domain\ntype AggregateRoot struct{}", false},
		{"vendor implementation", "vendor/domain/order.py", "class Order(AggregateRoot): pass", false},
		{"documentation only", "ddd.md", "class Order(AggregateRoot): pass", false},
		{"manifest only", "package.json", `{"description":"AggregateRoot ValueObject DomainEvent","dependencies":{"ddd-framework":"1"}}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			picked := reviews(t, tree(t, c.file+"\x00"+c.body), []string{"ddd-review"}, prompt.Set{})
			wantNames := []string{}
			if c.want {
				wantNames = []string{"ddd-review"}
			}
			if got := pickedNames(picked); !slices.Equal(got, wantNames) {
				t.Fatalf("DDD picks = %v, want %v; picks: %+v", got, wantNames, picked)
			}
			if c.want && (picked[0].Weight != 1 || !strings.Contains(picked[0].Reason, "source")) {
				t.Fatalf("one domain signal should justify one pass with source evidence: %+v", picked)
			}
		})
	}
}

// specialtyReviews are the game, graphics and machine-level performance
// reviews: each has a subject only some trees hold, so each needs evidence of
// that subject and never fires on an ordinary web, backend or CLI tree.
// bench-review and cispeed-review are left out on purpose: a backend with
// benchmarks or a CI gate is their ordinary ground. Where cispeed-review must
// not fire is held by TestFastSuggestGuardsHoldTheirSecondEvidence.
var specialtyReviews = []string{
	"gpuperf-review", "gpubench-review", "hotpath-review", "simd-review",
	"gfxassets-review", "render-review", "assetpipe-review", "animation-review",
	"gamearch-review", "gameloop-review", "netcode-review", "buildspeed-review",
}

// gamePerfPool is every review the game and performance rules can propose,
// plus code-review as the positive control an empty proposal cannot pass.
var gamePerfPool = append([]string{"code-review", "bench-review", "cispeed-review"}, specialtyReviews...)

// numbered returns n file names built from a pattern holding one %d, with an
// optional body, for the rules that need a tree of a real size.
func numbered(n int, pattern, body string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf(pattern, i)
		if body != "" {
			out[i] += "\x00" + body
		}
	}
	return out
}

// pastTheHead pushes what follows it below the 4 KB head peek reads, the way
// a renderer's includes come first and its drawing calls far below them.
var pastTheHead = strings.Repeat("// a line of the file that the head read never reaches past this point\n", 64)

// namesReason reports whether a printed reason list holds reason as one of its
// entries rather than inside a longer one: "shader sources" is also a part of
// the engine shader rule's reason.
func namesReason(printed, reason string) bool {
	return printed == reason || strings.HasPrefix(printed, reason+", ") ||
		strings.HasSuffix(printed, ", "+reason) || strings.Contains(printed, ", "+reason+", ")
}

// Every game and performance rule has a tree that proposes each of its
// reviews, and the printed reason names the evidence that did. A rule with
// several second pieces of evidence has a tree for each.
func TestFastSuggestProposesGameAndPerformanceReviews(t *testing.T) {
	draws := "src/draw.c\x00void draw(VkCommandBuffer c) { vkCmdDraw(c, 3, 1, 0, 0); }\n"
	glsl := []string{"shaders/sky.glsl", "shaders/sea.glsl", "shaders/sun.glsl"}
	gpu := []string{"gpuperf-review", "render-review"}
	unity := "Assets/Scripts/Player.cs\x00using UnityEngine;\npublic class Player : MonoBehaviour {}\n"
	sdl := "src/main.c\x00#include <SDL3/SDL.h>\nint main(void) { SDL_Event e; while (SDL_PollEvent(&e)) {} return 0; }\n"
	winitLoop := "src/main.rs\x00use winit::event_loop::EventLoop;\nfn step(time: Res<Time<Fixed>>) {}\n"
	saveReason := "game save code beside game engine code, a frame loop or a window library"
	windowLoop := "a window library beside drawing code, shaders or a frame loop"
	hotWindow := "a window or frame library beside a frame loop, drawing calls, shaders or SIMD"
	socketReason := "game code beside sockets or RPCs"
	loaders := "image, font or model loaders beside something that draws frames"
	build := "a large compiled source tree with a build system"
	gate := "CI definitions or a pre-push or pre-commit hook beside a test suite"
	cases := []struct {
		reason  string
		reviews []string
		files   []string
	}{
		{"shader sources", gpu, []string{"shaders/sky.wgsl", "shaders/water.wgsl", "src/main.rs\x00fn main() {}\n"}},
		// One .vert in forty files is under the floor; its .frag partners
		// bring the shaders to three.
		{"shader sources", gpu, append(numbered(37, "src/f%02d.cpp", "int f() { return 0; }\n"), "shaders/tri.vert", "shaders/tri.frag", "shaders/post.frag")},
		{"graphics API draw or present calls", gpu, []string{"src/present.c\x00#include <vulkan/vulkan.h>\nvoid present(VkQueue q) { vkQueuePresentKHR(q, &info); }\n"}},
		{"graphics API draw or present calls", gpu, []string{"src/gl.ts\x00export function compile(gl: WebGL2RenderingContext) { const s = gl.createShader(gl.VERTEX_SHADER); return s; }\n"}},
		{"graphics API draw or present calls", gpu, []string{"src/main.cpp\x00#include <glad/glad.h>\n#include <GLFW/glfw3.h>\nvoid frame() { glDrawArrays(GL_TRIANGLES, 0, 3); glfwSwapBuffers(w); }\n"}},
		{"graphics API draw or present calls", gpu, []string{"Sources/R/Renderer.swift\x00import MetalKit\nclass Renderer: NSObject, MTKViewDelegate {}\n"}},
		{"a graphics API header beside a window library", gpu, []string{"src/renderer.cpp\x00#include <vulkan/vulkan.h>\n#include <GLFW/glfw3.h>\n" + pastTheHead + "void draw(VkCommandBuffer c) { vkCmdDraw(c, 3, 1, 0, 0); }\n"}},
		{"a 3D or 2D drawing library", []string{"render-review"}, []string{"src/main.ts\x00import * as THREE from 'three';\nconst renderer = new THREE.WebGLRenderer();\n"}},
		{"a 3D or 2D drawing library", []string{"render-review"}, []string{"main.cpp\x00#include <SFML/Graphics.hpp>\nint main() { sf::RenderWindow w; while (w.isOpen()) { w.clear(); w.display(); } }\n"}},
		{"engine shader sources beside a game engine project or engine code", []string{"gpuperf-review"}, []string{"project.godot", "scenes/main.tscn", "shaders/water.gdshader"}},
		{"engine shader sources beside a game engine project or engine code", []string{"gpuperf-review"}, []string{"Runtime/Water.cs\x00using UnityEngine;\npublic class Water : MonoBehaviour {}\n", "Shaders/Water.shader"}},
		{"GPU timestamp queries", []string{"gpubench-review"}, []string{"src/timing.c\x00void mark(VkCommandBuffer c) { vkCmdWriteTimestamp(c, stage, pool, 0); }\n"}},
		{"drawing code or shaders beside a benchmark suite", []string{"gpubench-review"}, []string{"src/gfx.rs\x00use wgpu::Surface;\npub struct Gfx { surface: wgpu::Surface<'static> }\n", "benches/frame.rs\x00use criterion::Criterion;\n"}},
		{"drawing code or shaders beside a benchmark suite", []string{"gpubench-review"}, append(slices.Clone(glsl), "bench/run.sh\x00#!/bin/sh\n", "src/main.c\x00int main(void) { return 0; }\n")},
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, []string{unity}},
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, []string{"main.go\x00package main\nimport rl \"github.com/gen2brain/raylib-go/raylib\"\nfunc main() { rl.InitWindow(800, 450, \"game\") }\n"}},
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, []string{"game.py\x00import pygame\nscreen = pygame.display.set_mode((640, 480))\nwhile True:\n    for event in pygame.event.get():\n        if event.type == pygame.KEYDOWN:\n            pass\n    pygame.display.flip()\n"}},
		// A pygame game that reads mouse clicks and loads its images, with no
		// key handler, and one written under the pg alias.
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, []string{"game.py\x00import pygame\nscreen = pygame.display.set_mode((640, 480))\nball = pygame.image.load('ball.png')\nfor event in pygame.event.get():\n    if event.type == pygame.MOUSEBUTTONDOWN:\n        pass\n"}},
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, []string{"game.py\x00import pygame as pg\nscreen = pg.display.set_mode((640, 480))\nkeys = pg.key.get_pressed()\n"}},
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, []string{"src/main.zig\x00const rl = @import(\"raylib\");\npub fn main() void { rl.initWindow(800, 450, \"game\"); }\n"}},
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, []string{"Game.cs\x00using Raylib_cs;\nclass Game { static void Main() { Raylib.InitWindow(800, 450, \"game\"); } }\n"}},
		// Unity's type names count beside three C# files.
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, numbered(3, "Assets/S%d.cs", "public class S : MonoBehaviour {}\n")},
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, append(numbered(60, "src/f%02d.c", "int f(void) { return 0; }\n"), numbered(3, "Assets/S%d.cs", "public class S : MonoBehaviour {}\n")...)},
		// Three files spelling the engine count in a tree of any size.
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, append(numbered(60, "src/f%02d.c", "int f(void) { return 0; }\n"), numbered(3, "src/game%d.c", "#include \"raylib.h\"\n")...)},
		// One file in twenty spelling the engine is a twentieth of the tree.
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, append(numbered(19, "src/f%02d.c", "int f(void) { return 0; }\n"), "src/game.c\x00#include \"raylib.h\"\n")},
		// A repository whose only code is games under examples/ is a game
		// repository: the examples are its program.
		{"game engine or framework code", []string{"gamearch-review", "gameloop-review"}, []string{"examples/snake/main.c\x00#include \"raylib.h\"\nint main(void) { InitWindow(800, 450, \"snake\"); }\n", "examples/pong/main.c\x00#include \"raylib.h\"\n", "Makefile\x00all:\n\tcc examples/snake/main.c\n"}},
		{"a multiplayer library beside a fixed-step or frame loop", []string{"gamearch-review"}, []string{"Server.cs\x00using LiteNetLib;\nclass Server { void FixedUpdate() {} }\n"}},
		// A production file named for what it draws, not a test.
		{"graphics API draw or present calls", gpu, []string{"src/DepthTest.cpp\x00#include <GL/glew.h>\nvoid depth() { glDrawArrays(GL_TRIANGLES, 0, 3); }\n"}},
		// A test by its own name, in a tests directory, exercises the
		// repository's own code.
		{"skeletal animation or animation runtime code", []string{"animation-review"}, []string{"tools/tests/test_animation.py\x00def test_skin():\n    ibm = gltf['skins'][0]['inverseBindMatrices']\n", "src/mesh.zig\x00pub fn draw() void {}\n"}},
		{"GPU block-compressed texture formats", []string{"gfxassets-review"}, []string{"src/ktx2.zig\x00const format = VK_FORMAT_BC7_UNORM_BLOCK;\n"}},
		{"GPU block-compressed texture formats with nothing that draws frames", []string{"assetpipe-review"}, []string{"src/encode.cpp\x00#include \"bc7enc.h\"\nconst DXGI_FORMAT f = DXGI_FORMAT_BC7_UNORM;\n"}},
		{"a game engine or framework that draws the frame", []string{"render-review", "gfxassets-review"}, []string{unity}},
		{saveReason, []string{"gamearch-review"}, []string{"main.lua\x00function love.update(dt)\nend\n", "save.lua\x00function save_game(slot)\nend\n"}},
		{saveReason, []string{"gamearch-review"}, []string{unity, "Assets/Scripts/Saves.cs\x00public static class Saves { public static void SaveGame(int slot) {} }\n"}},
		{saveReason, []string{"gamearch-review"}, []string{"project.godot", "save.gd\x00func save_game(slot):\n\tpass\n"}},
		{saveReason, []string{"gamearch-review"}, []string{"src/main.c\x00#include <SDL2/SDL.h>\nint main(void) { SDL_Event e; while (SDL_PollEvent(&e)) {} SDL_RenderPresent(r); return 0; }\n", "src/save.c\x00int save_game(const char *path) { return 0; }\n"}},
		{"a fixed-step or frame loop", []string{"gameloop-review", "hotpath-review"}, []string{"main.lua\x00function love.update(dt)\n  world:step(dt)\nend\n"}},
		{windowLoop, []string{"gameloop-review"}, []string{sdl, draws}},
		{windowLoop, []string{"gameloop-review"}, append(slices.Clone(glsl), "src/main.c\x00#include <GLFW/glfw3.h>\nint main(void) { glfwPollEvents(); return 0; }\n")},
		{windowLoop, []string{"gameloop-review"}, []string{winitLoop}},
		{"a multiplayer transport or replication library", []string{"netcode-review"}, []string{"src/net.c\x00#include <enet/enet.h>\nENetHost *open(void) { return enet_host_create(&addr, 32, 2, 0, 0); }\n"}},
		{socketReason, []string{"netcode-review"}, []string{"src/game.js\x00import Phaser from 'phaser';\nimport { io } from 'socket.io-client';\nconst game = new Phaser.Game(config);\n"}},
		{socketReason, []string{"netcode-review"}, []string{"main.lua\x00local websocket = require('websocket')\nfunction love.update(dt)\nend\n"}},
		{socketReason, []string{"netcode-review"}, []string{"project.godot", "net.gd\x00@rpc(\"any_peer\")\nfunc move(dir):\n\tpass\n"}},
		{"skeletal animation or animation runtime code", []string{"animation-review"}, []string{"Source/Hero/HeroAnim.h\x00#pragma once\nclass UHeroAnim : public UAnimInstance {};\n"}},
		{"skeletal animation or animation runtime code", []string{"animation-review"}, []string{"src/hero.cpp\x00#include <spine/spine.h>\nusing namespace spine;\n"}},
		{"sprite or skeletal animation files", []string{"animation-review"}, []string{"art/hero.aseprite", "main.lua\x00function love.load()\nend\n"}},
		{"sprite or skeletal animation files", []string{"animation-review"}, []string{"art/hero.aseprite", "art/slime.aseprite", "art/door.aseprite"}},
		{"sprite or skeletal animation files", []string{"animation-review"}, []string{"assets/dragon_ske.json", "src/main.ts\x00export const x = 1;\n"}},
		{"native art sources", []string{"assetpipe-review"}, []string{"art/hero.blend", "art/tree.blend", "art/rock.blend", "tools/pack.py\x00import json\n"}},
		{"native art sources", []string{"assetpipe-review"}, []string{"art/hero.blend", "tools/export.py\x00import bpy\nbpy.ops.export_scene.gltf(filepath=out)\n"}},
		{"native art sources", []string{"assetpipe-review"}, []string{"art/hero.blend", draws}},
		{"an asset export script or import hook", []string{"assetpipe-review"}, []string{"tools/export.py\x00import bpy\nbpy.ops.export_scene.gltf(filepath=out)\n"}},
		{"an asset export script or import hook", []string{"assetpipe-review"}, []string{"tools/sheets.sh\x00#!/bin/sh\naseprite -b art/hero.aseprite --sheet out/hero.png\n"}},
		{"GPU texture files beside something that draws frames", []string{"gfxassets-review", "assetpipe-review"}, append(slices.Clone(glsl), "assets/sky.dds")},
		{"GPU texture files beside something that draws frames", []string{"gfxassets-review", "assetpipe-review"}, []string{"assets/rock.ktx2", draws}},
		{"texture creation or upload calls beside something that draws frames", []string{"gfxassets-review"}, []string{"src/texture.c\x00void upload(VkDevice d) { vkCreateImage(d, &info, NULL, &image); }\n", draws}},
		{loaders, []string{"gfxassets-review", "assetpipe-review"}, []string{"src/load.c\x00#include \"stb_image.h\"\n", draws}},
		{loaders, []string{"gfxassets-review", "assetpipe-review"}, append(slices.Clone(glsl), "src/model.cpp\x00#include \"tiny_gltf.h\"\n")},
		{loaders, []string{"gfxassets-review", "assetpipe-review"}, []string{"project.godot", "src/import.cpp\x00#include \"ufbx.h\"\n"}},
		{loaders, []string{"gfxassets-review", "assetpipe-review"}, []string{"src/main.rs\x00use bevy::prelude::*;\nuse gltf::Gltf;\n"}},
		{loaders, []string{"gfxassets-review", "assetpipe-review"}, []string{"src/main.ts\x00import { GLTFLoader } from 'three/addons/loaders/GLTFLoader.js';\n"}},
		{loaders, []string{"gfxassets-review", "assetpipe-review"}, []string{"src/main.cpp\x00#include <vulkan/vulkan.h>\n#include <GLFW/glfw3.h>\n#include \"stb_image.h\"\n"}},
		{"SIMD intrinsics or vector types", []string{"simd-review"}, []string{"src/sum.c\x00#include <immintrin.h>\n__m256 zero(void) { return _mm256_setzero_ps(); }\n"}},
		{"SIMD intrinsics or vector types", []string{"simd-review"}, []string{"kernels/blur.ispc", "src/main.c\x00int main(void) { return 0; }\n"}},
		{"SIMD intrinsics or vector types", []string{"simd-review"}, []string{"src/simd/sum.rs\x00pub fn sum(v: &[f32]) -> f32 { v.iter().sum() }\n"}},
		{"SIMD intrinsics or vector types", []string{"simd-review"}, []string{"Makefile\x00all:\n\tcc -march=native -O2 -o x main.c\n", "main.c\x00int main(void) { return 0; }\n"}},
		{"SIMD intrinsics or vector types", []string{"simd-review"}, []string{"Cargo.toml\x00[package]\nname=\"x\"\nversion=\"0.1.0\"\n", ".cargo/config.toml\x00[build]\nrustflags=[\"-C\",\"target-cpu=native\"]\n", "src/main.rs\x00fn main(){}\n"}},
		{"SIMD intrinsics or vector types", []string{"simd-review"}, []string{"Makefile\x00export GOAMD64 := v3\nall:\n\tgo build ./...\n", "main.go\x00package main\nfunc main(){}\n"}},
		// Go's assembler spells SSE and AVX its own way, and Go code asks
		// cpuid or x/sys/cpu for the features.
		{"SIMD intrinsics or vector types", []string{"simd-review"}, []string{"sum_amd64.s\x00TEXT ·sum(SB), NOSPLIT, $0-32\n\tMOVOU (SI), X0\n\tPSHUFB X1, X0\n\tRET\n"}},
		{"SIMD intrinsics or vector types", []string{"simd-review"}, []string{"cpu.go\x00package fast\nimport \"github.com/klauspost/cpuid/v2\"\nvar avx2 = cpuid.CPU.Supports(cpuid.AVX2)\n"}},
		{hotWindow, []string{"hotpath-review"}, []string{sdl, draws}},
		{hotWindow, []string{"hotpath-review"}, []string{winitLoop}},
		{hotWindow, []string{"hotpath-review"}, []string{"src/main.c\x00#include <SDL2/SDL.h>\n#include <immintrin.h>\nint main(void) { return 0; }\n"}},
		{hotWindow, []string{"hotpath-review"}, append(slices.Clone(glsl), "src/main.c\x00#include <GLFW/glfw3.h>\nint main(void) { glfwPollEvents(); return 0; }\n")},
		{"an audio-callback library", []string{"hotpath-review"}, []string{"src/synth.cpp\x00#include <portaudio.h>\nint main() { return 0; }\n"}},
		{"an audio-callback library", []string{"hotpath-review"}, []string{"src/Plugin.h\x00class Synth : public juce::AudioProcessor {};\n"}},
		{build, []string{"buildspeed-review"}, append(numbered(30, "src/f%02d.cpp", "int f() { return 0; }\n"), "CMakeLists.txt\x00add_executable(app main.cpp)\n")},
		{build, []string{"buildspeed-review"}, append(numbered(30, "src/m%02d.rs", "pub fn f() {}\n"), "Cargo.toml\x00[package]\nname = \"app\"\n")},
		{build, []string{"buildspeed-review"}, append(numbered(200, "internal/p/f%03d.go", "package p\n"), "go.mod\x00module example.org/big\n")},
		{build, []string{"buildspeed-review"}, append(numbered(30, "Sources/F%02d.m", "#import <Foundation/Foundation.h>\n"), "App.xcodeproj/project.pbxproj")},
		{gate, []string{"cispeed-review"}, []string{".github/workflows/ci.yml", "main.go\x00package main\n", "main_test.go\x00package main\n"}},
		{gate, []string{"cispeed-review"}, []string{"web/.husky/pre-push", "src/sum.js\x00export const sum = (a, b) => a + b;\n", "src/sum.test.js"}},
		{"benchmarks", []string{"bench-review"}, []string{"bench/run.sh\x00#!/bin/sh\n", "src/lib.rs\x00pub fn parse() {}\n"}},
		{"benchmarks", []string{"bench-review"}, []string{"tools/bench_parse.py\x00import time\n", "src/parse.py\x00def parse(): pass\n"}},
		{"benchmarks", []string{"bench-review"}, []string{"parse_bench_test.go\x00package parse\n", "parse.go\x00package parse\n"}},
		{"benchmarks", []string{"bench-review"}, []string{"asv.conf.json", "src/parse.py\x00def parse(): pass\n"}},
		{"benchmarks", []string{"bench-review"}, []string{"load/smoke.js\x00import http from 'k6/http';\nexport default function () { http.get(url); }\n"}},
		// A measurement is as often written as a test, so a test file's
		// harness and timing queries count where its game code does not.
		{"benchmarks", []string{"bench-review"}, []string{"tests/test_parse.py\x00def test_parse(benchmark):\n    benchmark(parse)\n", "src/parse.py\x00def parse(): pass\n"}},
		{"GPU timestamp queries", []string{"gpubench-review"}, []string{"tests/frame_time_test.c\x00void mark(VkCommandBuffer c) { vkCmdWriteTimestamp(c, stage, pool, 0); }\n"}},
	}
	for _, c := range cases {
		first, _, _ := strings.Cut(c.files[0], "\x00")
		t.Run(c.reason+" from "+first, func(t *testing.T) {
			got := map[string]string{}
			for _, s := range reviews(t, tree(t, c.files...), gamePerfPool, prompt.Set{}) {
				got[s.Name] = s.Reason
			}
			for _, review := range c.reviews {
				if !namesReason(got[review], c.reason) {
					t.Errorf("%s: reason %q, want it to name %q; picks: %v", review, got[review], c.reason, got)
				}
			}
		})
	}
}

// Every file name and extension a rule looks for proposes its review on its
// own, so no entry of a list is dead and a typo in one fails here.
func TestFastSuggestKnowsEachFileItLooksFor(t *testing.T) {
	draws := "src/draw.c\x00void draw(VkCommandBuffer c) { vkCmdDraw(c, 3, 1, 0, 0); }\n"
	code := "src/main.py\x00import json\n"
	type row struct {
		review string
		files  []string
	}
	var rows []row
	for _, ext := range []string{".glsl", ".hlsl", ".hlsli", ".wgsl", ".metal", ".vert", ".tesc", ".tese", ".slang"} {
		rows = append(rows, row{"gpuperf-review", numbered(3, "shaders/s%d"+ext, "")})
	}
	for _, root := range []string{"project.godot", "game.project", "Hero.uproject", "Plugins/Fx/Fx.uplugin", "game.yyp", "ProjectSettings/ProjectVersion.txt"} {
		rows = append(rows, row{"gamearch-review", []string{root}})
	}
	for _, ext := range []string{".tscn", ".uasset", ".umap", ".unity"} {
		rows = append(rows, row{"gamearch-review", numbered(3, "content/c%d"+ext, "")})
	}
	for _, ext := range []string{".gdshader", ".shader", ".usf", ".ush"} {
		rows = append(rows, row{"gpuperf-review", []string{"project.godot", "shaders/water" + ext}})
	}
	for _, ext := range []string{".ktx", ".ktx2", ".dds", ".basis"} {
		rows = append(rows, row{"gfxassets-review", []string{"assets/tex" + ext, draws}})
	}
	for _, ext := range []string{".blend", ".aseprite", ".kra", ".ldtk"} {
		rows = append(rows, row{"assetpipe-review", append(numbered(3, "art/a%d"+ext, ""), code)})
	}
	for _, ext := range []string{".aseprite", ".spine"} {
		rows = append(rows, row{"animation-review", numbered(3, "art/a%d"+ext, "")})
	}
	rows = append(rows, row{"simd-review", []string{"kernels/k.ispc", code}}, row{"simd-review", []string{"src/simd/k.py\x00import json\n"}})
	for _, flag := range []string{"CFLAGS += -march=native\n", "CFLAGS += -mavx2\n", "GOAMD64=v3\n"} {
		rows = append(rows, row{"simd-review", []string{"Makefile\x00" + flag}})
	}
	rows = append(rows, row{"simd-review", []string{"meson.build\x00project('x', 'c', default_options: ['c_args=-march=native'])\n"}})
	rows = append(rows, row{"simd-review", []string{"CMakeLists.txt\x00set(CMAKE_CXX_FLAGS \"-mavx2\")\n"}})
	c30 := numbered(30, "src/f%02d.c", "int f(void) { return 0; }\n")
	for _, system := range [][]string{
		{"Makefile"}, {"GNUmakefile"}, {"CMakeLists.txt"}, {"meson.build"}, {"build.ninja"}, {"build.zig"},
		{"Cargo.toml"}, {"Package.swift"}, {"BUILD.bazel"}, {"MODULE.bazel"}, {"WORKSPACE.bazel"},
		{"build.gradle"}, {"build.gradle.kts"}, {"pom.xml"}, {"build.sbt"}, {"go.mod"},
		{"App.xcodeproj/project.pbxproj"}, {"BUILD", "WORKSPACE"}, {"app.vcxproj"}, {"App.sln"}, {"App.csproj"},
	} {
		rows = append(rows, row{"buildspeed-review", append(slices.Clone(c30), system...)})
	}
	for _, ext := range []string{".c", ".cc", ".cpp", ".cxx", ".rs", ".zig", ".swift", ".mm", ".java", ".kt", ".scala", ".cs"} {
		rows = append(rows, row{"buildspeed-review", append(numbered(30, "src/f%02d"+ext, ""), "CMakeLists.txt")})
	}
	// F# counts beside its project file, as Objective-C does beside Xcode's.
	rows = append(rows, row{"buildspeed-review", append(numbered(30, "src/F%02d.fs", "module F\n"), "App.fsproj")})
	// A window library and SIMD beside native code in each native language.
	for _, ext := range []string{".c", ".cc", ".cpp", ".cxx", ".rs", ".zig", ".swift"} {
		rows = append(rows, row{"hotpath-review", []string{"src/main" + ext + "\x00#include <SDL2/SDL.h>\n#include <immintrin.h>\n"}})
	}
	for _, gate := range []string{
		".github/workflows/ci.yml", ".gitlab-ci.yml", ".drone.yml", "Jenkinsfile", ".travis.yml",
		"azure-pipelines.yml", "bitbucket-pipelines.yml", ".cirrus.yml", "appveyor.yml", ".appveyor.yml",
		".woodpecker.yml", ".woodpecker/test.yml", ".forgejo/workflows/ci.yml", ".gitea/workflows/ci.yml",
		".circleci/config.yml", ".buildkite/pipeline.yml", ".pre-commit-config.yaml", "lefthook.yml",
		".lefthook.yml", "lefthook.yaml", ".husky/pre-commit", ".githooks/pre-commit", "scripts/pre-push",
	} {
		rows = append(rows, row{"cispeed-review", []string{gate, "a.py\x00x = 1\n", "tests/test_a.py\x00import a\n"}})
	}
	for _, bench := range []string{
		"bench/a.txt", "benches/a.txt", "benchmark/a.txt", "benchmarks/a.txt", "asv.conf.json", "locustfile.py",
		"bench_test.go", "parse_bench_test.go", "benchmark_test.go", "benchmarks_test.go", "parse_benchmark_test.go", "parse_bench.rs", "parse_benchmark.py",
		"parse.bench.ts", "parse.bench.js", "bench_parse.py",
	} {
		rows = append(rows, row{"bench-review", []string{bench, code}})
	}
	for _, r := range rows {
		first, _, _ := strings.Cut(r.files[len(r.files)-1], "\x00")
		if len(r.files) > 1 && r.review != "buildspeed-review" {
			first, _, _ = strings.Cut(r.files[0], "\x00")
		}
		t.Run(r.review+" from "+first, func(t *testing.T) {
			for _, s := range reviews(t, tree(t, r.files...), gamePerfPool, prompt.Set{}) {
				if s.Name == r.review {
					return
				}
			}
			t.Errorf("%v did not propose %s", r.files, r.review)
		})
	}
}

// cispeed-review's evidence says only that a gate exists, not that it is slow,
// so it ranks below every review with specific evidence and is the one an
// unproductive history drops.
func TestFastSuggestCIGateRanksLast(t *testing.T) {
	picked := reviews(t, tree(t, ".github/workflows/ci.yml", "src/sum.c\x00#include <immintrin.h>\n", "tests/sum_test.c"), gamePerfPool, prompt.Set{})
	if len(picked) == 0 || picked[len(picked)-1].Name != "cispeed-review" {
		t.Fatalf("cispeed-review does not rank last: %+v", picked)
	}
	home := t.TempDir()
	dir := tree(t, ".github/workflows/ci.yml", "src/sum.c\x00int x;\n", "tests/sum_test.c")
	t.Setenv("GAUNTLET_HOME", home)
	writeHistory(t, home, dir, "cispeed-review", 3, 0)
	after := reviews(t, dir, gamePerfPool, prompt.Set{})
	// The absence loop below is vacuous on an empty result: a suggester
	// that dropped every review under this history would pass it while
	// proposing nothing. The tree's source evidence must still propose
	// code-review, proving the loop ran over a live suggestion set.
	if reasonOf(after, "code-review") == "" {
		t.Fatalf("after the history, picks = %+v, want code-review still proposed from the tree's sources", after)
	}
	for _, s := range after {
		if s.Name == "cispeed-review" {
			t.Fatalf("cispeed-review finished three times without a change here and is still proposed: %+v", s)
		}
	}
}

// An engine project is evidence for the reviews of what a game is built from,
// but the engine owns the frame and its hot loops: the GPU cost, GPU timing and
// hot-path reviews need the project's own shaders, timing code or loops.
func TestFastSuggestEngineProjectLeavesTheFrameToTheEngine(t *testing.T) {
	for _, project := range [][]string{
		{"project.godot", "scenes/main.tscn", "scenes/player.tscn"},
		{"ProjectSettings/ProjectVersion.txt", "Assets/Scenes/Main.unity"},
		{"Hero.uproject", "Content/Maps/Start.umap"},
	} {
		t.Run(project[0], func(t *testing.T) {
			got := map[string]string{}
			for _, s := range reviews(t, tree(t, project...), gamePerfPool, prompt.Set{}) {
				got[s.Name] = s.Reason
			}
			for _, want := range []string{"gamearch-review", "gameloop-review", "animation-review", "assetpipe-review", "render-review"} {
				if !strings.Contains(got[want], "a game engine project") {
					t.Errorf("%s: reason %q, want it to name a game engine project", want, got[want])
				}
			}
			for _, no := range []string{"gpuperf-review", "gpubench-review", "hotpath-review"} {
				if got[no] != "" {
					t.Errorf("an engine project with no code of its own proposed %s: %s", no, got[no])
				}
			}
		})
	}
	// The project's own shader is the evidence gpuperf-review needs.
	shaded := map[string]string{}
	for _, s := range reviews(t, tree(t, "project.godot", "scenes/main.tscn", "shaders/water.gdshader"), gamePerfPool, prompt.Set{}) {
		shaded[s.Name] = s.Reason
	}
	if !namesReason(shaded["gpuperf-review"], "engine shader sources beside a game engine project or engine code") {
		t.Errorf("an engine project's own shader: gpuperf-review reason %q", shaded["gpuperf-review"])
	}
}

// The failure to avoid above all: a specialty review proposed for a tree that
// does not hold its subject. Each tree is an ordinary program that spells the
// words the rule table looks for in their ordinary sense (a skeleton loader,
// WebGL detection, load_game in a sports feed, an SDL event loop, OpenMP
// threads, a depth camera, a Blender add-on) and holds none of the subjects.
func TestFastSuggestKeepsSpecialtyReviewsOffOrdinaryTrees(t *testing.T) {
	cases := []struct {
		name  string
		files []string
	}{
		{"a React web app", []string{
			"package.json\x00{\"dependencies\":{\"react\":\"18.0.0\",\"react-dom\":\"18.0.0\"}}",
			"src/index.tsx\x00import React from 'react';\nimport ReactDOM from 'react-dom';\nReactDOM.render(<App />, document.getElementById('root'));\n",
			"src/Chart.tsx\x00export function Chart() {\n  const ref = useRef<HTMLCanvasElement>(null);\n  useEffect(() => { const ctx = ref.current!.getContext('2d'); ctx.fillRect(0, 0, 10, 10); requestAnimationFrame(draw); }, []);\n  return <canvas ref={ref} />;\n}\n",
			"src/api.ts\x00export async function load() { const r = await fetch('/api/items'); return r.json(); }\n",
			"src/App.css\x00@keyframes spin { from { transform: rotate(0deg); } }\n",
			"src/App.test.tsx\x00test('renders', () => { render(<App />); });\n",
			"public/index.html", "assets/logo.png", "assets/hero.png", "assets/sprites.svg",
			".github/workflows/ci.yml",
		}},
		{"an Electron app with a skeleton loader and WebGL detection", []string{
			"package.json\x00{\"main\":\"main.js\",\"dependencies\":{\"electron\":\"30.0.0\",\"react\":\"18.0.0\"}}",
			"main.js\x00const { app, BrowserWindow } = require('electron');\napp.whenReady().then(() => new BrowserWindow().loadFile('index.html'));\n",
			"src/Skeleton.tsx\x00import { keyframes } from 'styled-components';\nexport const skeletonAnimation = keyframes`from { opacity: 0.4 } to { opacity: 1 }`;\nexport function SkeletonAnimation() { return <div className=\"skeleton\" />; }\n",
			"src/features.ts\x00export function supportsWebGL(): boolean {\n  const canvas = document.createElement('canvas');\n  return !!(canvas.getContext('webgl2') || canvas.getContext(\"webgl\"));\n}\n",
			"src/charts/AnimationGraph.tsx\x00export class AnimationGraph { animationLibrary = new Map(); }\n",
			"src/ai.ts\x00export async function aiAnimation(prompt: string) { const aiAnimation = await fetch('/api/animate'); return aiAnimation.json(); }\n",
			"index.html", "src/App.css",
		}},
		{"a Python sports-data and chess service", []string{
			"pyproject.toml\x00[project]\nname = 'feeds'\nversion = '1.0'\n",
			"feeds/games.py\x00from fastapi import FastAPI\napp = FastAPI()\ndef load_game(game_id):\n    return db.fetch(game_id)\ndef save_game(game):\n    db.store(game)\ndef savegame_path(game_id):\n    return f'/data/{game_id}.pgn'\n",
			"feeds/chess.py\x00import chess\ndef loadgame(pgn):\n    return chess.pgn.read_game(pgn)\n",
			"feeds/model.py\x00import numpy as np\nclient_prediction = model.predict(features)\ninterpolation_delay = 0.25\ninterp_delay = interpolation_delay\n",
			"feeds/backup.py\x00def delta_snapshot(volume):\n    return volume.snapshot(incremental=True)\n",
			"feeds/bot.py\x00nakama = 'friend'\ndef greet(user):\n    return f'hello {nakama}'\n",
			"tests/test_games.py\x00import pytest\n",
		}},
		{"an SDL2 image viewer with OpenMP on CMake", []string{
			"CMakeLists.txt\x00cmake_minimum_required(VERSION 3.20)\nfind_package(SDL2 REQUIRED)\nfind_package(OpenMP)\nadd_executable(view main.c decode.c filter.c)\n",
			"main.c\x00#include <SDL2/SDL.h>\n#include \"stb_image.h\"\nint main(void) {\n  SDL_Event e;\n  while (SDL_PollEvent(&e)) { if (e.type == SDL_QUIT) break; }\n  SDL_GL_SwapWindow(win);\n  return 0;\n}\n",
			"filter.c\x00#include <omp.h>\nvoid blur(float *img, int n) {\n#pragma omp parallel for\n  for (int i = 0; i < n; i++) img[i] *= 0.5f;\n}\n",
			"decode.c\x00#define STB_IMAGE_IMPLEMENTATION\n#include \"stb_image.h\"\nfloat depth_buffer[640 * 480];\nunsigned char zbuffer_compressed[64];\nint zbuffer;\n",
			"stb_image.h\x00/* stb_image - public domain image loader */\n",
			"README.md",
		}},
		{"a Go HTTP service with SQL and benchmarks", []string{
			"go.mod\x00module example.org/svc\n",
			"main.go\x00package main\nimport \"net/http\"\nfunc main() { http.ListenAndServe(\":8080\", nil) }\n",
			"store.go\x00package main\nimport \"database/sql\"\nfunc open() (*sql.DB, error) { return sql.Open(\"postgres\", \"\") }\n",
			"bench_test.go\x00package main\nimport \"testing\"\nfunc BenchmarkHandler(b *testing.B) { for i := 0; i < b.N; i++ { handle() } }\n",
			"migrations/001_init.sql\x00create table items (id int);\n",
			"Dockerfile", "Makefile\x00build:\n\tgo build ./...\n",
		}},
		{"a Python CLI", []string{
			"pyproject.toml\x00[project]\nname = 'tool'\nversion = '1.0'\n",
			"src/tool/cli.py\x00import argparse\nimport sys\ndef main():\n    p = argparse.ArgumentParser()\n    p.parse_args(sys.argv[1:])\n",
			"src/tool/render.py\x00def render(template, items):\n    return template.format(items=items)\n",
			"tests/test_cli.py\x00import pytest\nfrom tool.cli import main\n",
			"README.md",
		}},
		{"a PyQt desktop app", []string{
			"app/window.py\x00from PyQt6.QtCore import QPropertyAnimation\nclass Window:\n    def start(self):\n        self.anim.finished.connect(self.animation_finished)\n    def animation_finished(self):\n        pass\n",
			"app/main.py\x00import sys\nfrom app.window import Window\n",
			"README.md",
		}},
		{"an Android app", []string{
			"app/src/main/java/org/example/Fader.java\x00package org.example;\nimport android.animation.ValueAnimator;\nclass Fader { private java.util.List<ValueAnimator> mAnimations; }\n",
			"app/src/main/java/org/example/Main.kt\x00package org.example\nclass Main\n",
			"app/build.gradle",
		}},
		{"a Kubernetes manifests repository", []string{
			"kustomization.yaml", "manifests/deployment.yaml", "manifests/service.yaml",
			"overlays/prod/kustomization.yaml", "README.md",
		}},
		{"a machine-learning repository", []string{
			"requirements.txt\x00torch\nnumpy\ngymnasium\npygame\n",
			"train.py\x00import torch\nimport numpy as np\ndevice = 'cuda' if torch.cuda.is_available() else 'cpu'\nfor step in range(max_steps):\n    loss.backward()\n",
			"model.py\x00import torch\nclass Net(torch.nn.Module):\n    def forward(self, x):\n        return x\n",
			"envs/grid.py\x00import pygame\nimport gymnasium as gym\nclass Grid(gym.Env):\n    pass\n",
			"kernels/fused_add.cu\x00__global__ void add(float *a, float *b) { a[threadIdx.x] += b[threadIdx.x]; }\n",
			"kernels/binding.cpp\x00#include <torch/extension.h>\n#include <vulkan/vulkan.h>\nvoid launch(torch::Tensor a);\n",
			"crates/infer/src/lib.rs\x00use wgpu::util::DeviceExt;\npub fn run() {}\n",
			"benchmarks/throughput.py\x00import time\nstart = time.perf_counter()\n",
		}},
		{"a document tool with FreeType and stb_image on CMake", []string{
			"CMakeLists.txt\x00cmake_minimum_required(VERSION 3.20)\nadd_executable(doc src/main.c src/render.c src/pdf.c)\ntarget_link_libraries(doc freetype)\n",
			"src/render.c\x00#include <ft2build.h>\n#include FT_FREETYPE_H\n#define STB_IMAGE_IMPLEMENTATION\n#include \"stb_image.h\"\nvoid draw_page(void) {}\n",
			"src/pdf.c\x00#include <stdio.h>\nvoid write_pdf(FILE *f) { fwrite(\"%PDF\", 1, 4, f); }\n",
			"src/main.c\x00#include <getopt.h>\nint main(int argc, char **argv) { return 0; }\n",
			"src/stb_image.h\x00/* stb_image - v2.30 - public domain image loader */\n",
			"README.md",
		}},
		{"a Rust CLI with a release profile and rayon", []string{
			"Cargo.toml\x00[package]\nname = \"total\"\nversion = \"0.1.0\"\n[dependencies]\nrayon = \"1\"\n[profile.release]\nstrip = true\nlto = true\n",
			"src/lib.rs\x00use rayon::prelude::*;\npub fn total(v: &[f64]) -> f64 { v.par_iter().sum() }\n",
			"src/main.rs\x00fn main() { println!(\"{}\", total::total(&[1.0])); }\n",
			"src/parse.rs\x00pub fn parse(s: &str) -> Vec<f64> { s.split(',').filter_map(|x| x.parse().ok()).collect() }\n",
			"tests/total.rs\x00#[test]\nfn sums() {}\n",
			"README.md",
		}},
		{"a Blender add-on with a data file", []string{
			"addon/__init__.py\x00import bpy\nbl_info = {'name': 'Rename'}\nclass Rename(bpy.types.Operator):\n    pass\n",
			"tests/scene.blend", "data/climate.dds", "data/water.basis", "README.md",
			"addon/util.py\x00def clean(name):\n    return name.strip()\n",
		}},
		{"a robotics repository", []string{
			"arm/control.py\x00from ufactory import XArmAPI\narm = XArmAPI('192.168.1.10')\n",
			"camera/depth.py\x00import numpy as np\ndepth_buffer = np.zeros((480, 640))\n",
			"fpga/build.py\x00sv_target = 'top.sv'\nsv_targets = [sv_target]\n",
			"README.md",
		}},
		{"a Go asset CLI with a .uasset in testdata", []string{
			"go.mod\x00module example.org/uasset\n",
			"main.go\x00package main\nimport \"os\"\nfunc main() { os.Exit(0) }\n",
			"testdata/sample.uasset", "testdata/Hero.cs\x00using UnityEngine;\npublic class Hero : MonoBehaviour {}\n", "README.md",
		}},
		{"a GDScript linter with engine fixtures", []string{
			"pyproject.toml\x00[project]\nname = 'gdlint'\nversion = '1.0'\n",
			"gdlint/main.py\x00import sys\ndef main():\n    return sys.argv\n",
			"tests/fixtures/project.godot", "tests/fixtures/main.tscn",
			"tests/fixtures/player.gd\x00extends CharacterBody2D\nfunc _physics_process(delta):\n\tmove_and_slide()\n",
			"tests/formatter/input.gd\x00func _ready():\n\tvar peer = ENetMultiplayerPeer.new()\n",
			"tests/test_lint.py\x00import pytest\n",
		}},
		{"a TypeScript SDK with a Unity example", []string{
			"package.json\x00{\"name\":\"sdk\",\"version\":\"1.0.0\"}",
			"src/index.ts\x00export const version = '1';\n",
			"examples/unity/ProjectSettings/ProjectVersion.txt", "examples/unity/Assets/Main.unity",
			"examples/unity/Assets/Player.cs\x00using UnityEngine;\npublic class Player : MonoBehaviour {}\n",
		}},
		{"a Go module with one stray scene file", []string{
			"go.mod\x00module example.org/tool\n", "main.go\x00package main\nfunc main() {}\n", "docs/demo.tscn", "README.md",
		}},
		{"a C program with a bundled Godot demo", []string{
			"Makefile\x00all:\n\tcc -o tool main.c\n", "main.c\x00int main(void) { return 0; }\n",
			"external/godot-demo/project.godot", "external/godot-demo/main.tscn",
		}},
		{"a Rust EPUB tool with a Spine type", []string{
			"Cargo.toml\x00[package]\nname = \"epub\"\n",
			"src/spine.rs\x00pub struct Spine { items: Vec<String> }\nimpl Spine { pub fn new() -> Spine { Spine { items: vec![] } } }\n",
			"src/book.rs\x00use crate::spine::Spine;\npub fn open() -> Spine { Spine::new() }\n",
			"src/binding.cpp\x00void Spine::add(Page p) { pages.push_back(p); }\n",
		}},
		{"a Java service serializing with Kryo", []string{
			"pom.xml",
			"src/main/java/org/example/Codec.java\x00package org.example;\nimport com.esotericsoftware.kryo.Kryo;\nclass Codec { Kryo kryo = new Kryo(); }\n",
		}},
		{"a chat web app on socket.io", []string{
			"package.json\x00{\"dependencies\":{\"socket.io\":\"4.7.0\",\"express\":\"4.0.0\"}}",
			"server.js\x00const express = require('express');\nconst io = require('socket.io')(server);\nio.on('connection', (s) => s.emit('hello'));\n",
			"client.js\x00import { io } from 'socket.io-client';\nconst ws = new WebSocket(url);\nconst socket = io();\n",
			"index.html",
		}},
		{"a Python microservice with nameko RPCs", []string{
			"service.py\x00from nameko.rpc import rpc\nclass Orders:\n    name = 'orders'\n    @rpc\n    def get(self, order_id):\n        return order_id\n",
		}},
		{"a C library with a BUILD notes file", append(numbered(30, "src/f%02d.c", "int f(void) { return 0; }\n"),
			"BUILD\x00Run ./configure, then make.\n", "configure\x00#!/bin/sh\n")},
		{"a reinforcement-learning environment that renders with pygame", []string{
			"requirements.txt\x00gymnasium\npygame\n",
			"envs/grid.py\x00import pygame\nimport gymnasium as gym\nclass Grid(gym.Env):\n    def render(self):\n        if self.window is None:\n            self.window = pygame.display.set_mode((512, 512))\n            self.clock = pygame.time.Clock()\n        pygame.display.flip()\n        self.clock.tick(4)\n",
			"train.py\x00import torch\n",
		}},
		{"a documentation site with .frag partials", []string{
			"docs/partials/header.frag", "docs/partials/footer.frag", "docs/partials/nav.frag",
			"build.py\x00import pathlib\n", "docs/index.md",
		}},
		{"a MATLAB toolbox with a mex Makefile", append(numbered(30, "toolbox/f%02d.m", "function y = f(x)\ny = x;\nend\n"),
			"Makefile\x00mex:\n\tmex src/fast.c\n")},
		{"a Vulkan compute library", []string{
			"CMakeLists.txt\x00project(nn)\n",
			"src/vkmat.cpp\x00#include <vulkan/vulkan.h>\nint create(VkDevice d) { return vkCreateImage(d, &info, 0, &image); }\n",
			"src/net.cpp\x00int run() { return 0; }\n",
		}},
		{"a chemistry tool with basis-set files", []string{
			"basis/sto-3g.basis", "basis/6-31g.basis", "basis/cc-pvdz.basis", "run.py\x00import numpy\n",
		}},
		{"a web app with one Aseprite logo", []string{
			"package.json\x00{}", "src/index.ts\x00export const x = 1;\n", "design/logo.aseprite", "public/index.html",
		}},
		{"a Go module of 199 files", append(numbered(199, "internal/p/f%03d.go", "package p\n"), "go.mod\x00module example.org/mid\n")},
		{"thirty C++ files with no build system", numbered(30, "src/f%02d.cpp", "int f() { return 0; }\n")},
		{"a 29-file CMake program", append(numbered(29, "src/f%02d.c", "int f(void) { return 0; }\n"), "CMakeLists.txt\x00project(a)\n")},
		{"a plant-growth model with a rootMotion variable", []string{
			"CMakeLists.txt\x00project(roots)\n", "src/tree.cpp\x00double rootMotion = 0; // root motion through the soil\n",
		}},
		{"a Python service with _mm_ attributes", []string{
			"models/pipeline.py\x00class Pipeline:\n    def __init__(self):\n        self._mm_handle = None\n        keys = [\"_mm_manager\", \"_mm_id\"]\n        getattr(self, \"_mm_manager\", None)\n",
		}},
		{"a Zig Unity-asset reader that names Unity's types", []string{
			"build.zig\x00const std = @import(\"std\");\n",
			"src/typetree.zig\x00// MonoBehaviour, ScriptableObject and PlayerPrefs blobs\nconst names = .{ \"MonoBehaviour\", \"ScriptableObject\", \"DontDestroyOnLoad\" };\n",
			"src/main.zig\x00const std = @import(\"std\");\n",
		}},
		{"a Python ripper that names MonoBehaviour", []string{
			"tools/extract/rip.py\x00import json\ndef mono(obj):\n    if obj.type == 'MonoBehaviour':\n        return obj.read_typetree()\n",
			"tools/extract/dump.py\x00MONO = 'MonoBehaviour'\n", "tools/extract/scan.py\x00KINDS = ['MonoBehaviour', 'ScriptableObject']\n",
		}},
		// One Unity script kept as evidence in a C# host of many files is not
		// the repository's game.
		{"a C# host with one stray Unity script", append(numbered(40, "src/Host/F%02d.cs", "namespace Host { class F {} }\n"),
			"evidence/playtest/Mod.cs\x00using UnityEngine;\npublic class Mod : MonoBehaviour {}\n")},
		{"a Python tool with a Unity project template", []string{
			"pyproject.toml\x00[project]\nname = 'pipe'\nversion = '1.0'\n",
			"src/pipe/cli.py\x00import argparse\n",
			"src/pipe/templates/UnityProject/ProjectSettings/ProjectVersion.txt",
			"src/pipe/templates/UnityProject/Assets/Main.unity",
			"src/pipe/templates/UnityProject/Assets/Editor/Build.cs\x00using UnityEngine;\nusing UnityEditor;\npublic static class Build { }\n",
		}},
		{"a WGSL parser with shader fixtures", []string{
			"Cargo.toml\x00[package]\nname = \"wgsl-parse\"\n", "src/lib.rs\x00pub fn parse(s: &str) {}\n",
			"tests/fixtures/a.wgsl", "tests/fixtures/b.wgsl", "tests/fixtures/c.wgsl", "tests/parse.rs\x00#[test]\nfn parses() {}\n",
		}},
		{"a GLSL linter with shader test inputs", []string{
			"package.json\x00{\"name\":\"glsl-lint\"}", "src/index.ts\x00export function lint(src: string) { return []; }\n",
			"test/fixtures/a.vert", "test/fixtures/a.frag", "test/fixtures/b.vert", "test/fixtures/b.frag",
		}},
		{"a Blender add-on with .blend test fixtures", []string{
			"addon/__init__.py\x00import bpy\nbl_info = {'name': 'Rename'}\n",
			"tests/fixtures/a.blend", "tests/fixtures/b.blend", "tests/fixtures/c.blend",
		}},
		{"a GDScript linter whose fixture is named like a test", []string{
			"gdlint/main.py\x00import sys\n",
			"tests/fixtures/test_player.gd\x00extends CharacterBody2D\nfunc _physics_process(delta):\n\tmove_and_slide()\n",
		}},
		{"a C linter with raylib games as examples", []string{
			"Makefile\x00all:\n\tcc -o lint src/lint.c\n", "src/lint.c\x00int main(void) { return 0; }\n",
			"examples/snake/main.c\x00#include \"raylib.h\"\n", "examples/pong/main.c\x00#include \"raylib.h\"\n",
		}},
		{"a GLSL repository of thirty .fs shaders with a Makefile", append(numbered(30, "shaders/s%02d.fs", "void main() {}\n"),
			"Makefile\x00all:\n\tglslc shaders/*.fs\n", "tools/pack.py\x00import json\n")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := map[string]string{}
			for _, s := range reviews(t, tree(t, c.files...), gamePerfPool, prompt.Set{}) {
				got[s.Name] = s.Reason
			}
			for _, no := range specialtyReviews {
				if got[no] != "" {
					t.Errorf("%s proposed %s: %s", c.name, no, got[no])
				}
			}
			// Every tree but the manifests holds code, so code-review is the
			// control that an empty proposal does not pass for the right reason.
			if got["code-review"] == "" && c.name != "a Kubernetes manifests repository" {
				t.Errorf("%s proposed %v, want code-review at least", c.name, got)
			}
		})
	}
}

// Each guard a game or performance rule carries (a threshold, a second piece
// of evidence, a test path left out) has a tree that holds the rest of the
// rule's evidence and not the guard's, so removing the guard proposes a review
// here. Where the tree's other evidence proposes something, that review is the
// control that an empty proposal does not pass.
func TestFastSuggestGuardsHoldTheirSecondEvidence(t *testing.T) {
	draws := "src/draw.c\x00void draw(VkCommandBuffer c) { vkCmdDraw(c, 3, 1, 0, 0); }\n"
	cases := []struct {
		name            string
		files           []string
		absent, present []string
	}{
		{"CI with no test suite", []string{".github/workflows/ci.yml", "main.tf", "src/a.py\x00x = 1\n"},
			[]string{"cispeed-review"}, []string{"code-review"}},
		{"a pre-commit hook with no test suite", []string{".pre-commit-config.yaml", "src/a.py\x00x = 1\n"},
			[]string{"cispeed-review"}, []string{"code-review"}},
		{"a Python program with a window and OpenGL draws", []string{"main.py\x00import sdl2\nfrom OpenGL.GL import *\nwhile sdl2.SDL_PollEvent(event):\n    glDrawArrays(GL_TRIANGLES, 0, 3)\n"},
			[]string{"hotpath-review"}, []string{"render-review", "gameloop-review"}},
		{"an SDL tool with a benchmark directory", []string{"CMakeLists.txt\x00project(t)\n", "main.c\x00#include <SDL2/SDL.h>\nint main(void) { SDL_Event e; while (SDL_PollEvent(&e)) {} return 0; }\n", "bench/run.sh\x00#!/bin/sh\n"},
			[]string{"hotpath-review", "gameloop-review"}, []string{"bench-review"}},
		{"one WGSL file in a forty-file tree", append(numbered(39, "src/f%02d.ts", "export const x = 1;\n"), "src/blur.wgsl"),
			[]string{"gpuperf-review", "render-review"}, []string{"code-review"}},
		{"an engine shader with no engine", []string{"materials/water.shader", "src/main.c\x00int main(void) { return 0; }\n"},
			[]string{"gpuperf-review"}, []string{"code-review"}},
		{"Unity's version file outside ProjectSettings", []string{"ProjectVersion.txt", "tool.py\x00import json\n"},
			[]string{"gamearch-review", "gameloop-review", "animation-review", "assetpipe-review", "render-review"}, []string{"code-review"}},
		{"two scene files", []string{"scenes/a.tscn", "scenes/b.tscn", "tool.py\x00import json\n"},
			[]string{"gamearch-review", "gameloop-review", "animation-review", "assetpipe-review", "render-review"}, []string{"code-review"}},
		{"an engine project in a samples directory", []string{"samples/UnitySample/ProjectSettings/ProjectVersion.txt", "tool.py\x00import json\n"},
			[]string{"gamearch-review", "gameloop-review", "animation-review", "assetpipe-review", "render-review"}, []string{"code-review"}},
		{"an engine project in a demo directory", []string{"demo/project.godot", "tool.py\x00import json\n"},
			[]string{"gamearch-review", "gameloop-review", "animation-review", "assetpipe-review", "render-review"}, []string{"code-review"}},
		{"an engine project in a test directory", []string{"tests/project.godot", "tool.py\x00import json\n"},
			[]string{"gamearch-review", "gameloop-review", "animation-review", "assetpipe-review", "render-review"}, []string{"code-review"}},
		{"art sources with no code", []string{"art/hero.blend", "art/tree.blend", "art/rock.blend", "README.md"},
			[]string{"assetpipe-review"}, []string{"doc-review"}},
		{"drawing code with no benchmark suite", []string{"src/present.c\x00void present(VkQueue q) { vkQueuePresentKHR(q, &info); }\n"},
			[]string{"gpubench-review"}, []string{"render-review"}},
		{"a frame loop with sockets but no game code", []string{"src/sim.c\x00#include <SDL2/SDL.h>\nint main(void) { SDL_Event e; while (SDL_PollEvent(&e)) {} sendto(fd, b, n, 0, &to, sizeof to); return 0; }\n"},
			[]string{"netcode-review"}, []string{"code-review"}},
		{"pygame input with no pygame window", []string{"bot.py\x00import pygame\nkeys = pygame.key.get_pressed()\n"},
			[]string{"gamearch-review", "gameloop-review"}, []string{"code-review"}},
		{"a GPU texture with no drawing code", []string{"assets/rock.ktx2", "assets/sand.ktx2", "assets/moss.ktx2", "tool.py\x00import json\n"},
			[]string{"gfxassets-review", "assetpipe-review"}, []string{"code-review"}},
		{"game engine code with nothing to load", []string{"Assets/Scripts/Player.cs\x00using UnityEngine;\npublic class Player : MonoBehaviour {}\n"},
			[]string{"assetpipe-review", "animation-review"}, []string{"gamearch-review"}},
		{"Unity's type names in two C# files", numbered(2, "Assets/S%d.cs", "public class S : MonoBehaviour {}\n"),
			[]string{"gamearch-review", "gameloop-review"}, []string{"code-review"}},
		{"engine code in one file of twenty-one", append(numbered(20, "src/f%02d.c", "int f(void) { return 0; }\n"), "src/game.c\x00#include \"raylib.h\"\n"),
			[]string{"gamearch-review", "gameloop-review"}, []string{"code-review"}},
		{"one file naming three engines among sixty-one", append(numbered(60, "src/f%02d.c", "int f(void) { return 0; }\n"), "src/port.c\x00#include \"raylib.h\"\n#include \"cocos2d.h\"\nusing UnityEngine;\n"),
			[]string{"gamearch-review", "gameloop-review"}, []string{"code-review"}},
		{"engine code in two files of forty-two", append(numbered(40, "src/f%02d.c", "int f(void) { return 0; }\n"), "src/a.c\x00#include \"raylib.h\"\n", "src/b.c\x00#include \"raylib.h\"\n"),
			[]string{"gamearch-review", "gameloop-review"}, []string{"code-review"}},
		{"games under examples beside the repository's own code", []string{"src/tool.c\x00int main(void) { return 0; }\n", "examples/snake/main.c\x00#include \"raylib.h\"\n"},
			[]string{"gamearch-review", "gameloop-review"}, []string{"code-review"}},
		{"an SDL image viewer on SDL's 2D renderer", []string{"CMakeLists.txt\x00project(view)\n", "main.c\x00#include <SDL2/SDL.h>\n#include \"stb_image.h\"\nint main(void) { SDL_Event e; while (SDL_PollEvent(&e)) {} SDL_RenderPresent(r); return 0; }\n"},
			[]string{"gameloop-review", "hotpath-review", "gpuperf-review"}, []string{"render-review"}},
		{"a multiplayer library with no frame loop", []string{"src/net.c\x00#include <enet/enet.h>\nENetHost *open(void) { return enet_host_create(&addr, 32, 2, 0, 0); }\n"},
			[]string{"gamearch-review"}, []string{"netcode-review"}},
		{"a frame loop with no multiplayer library", []string{"main.lua\x00function love.update(dt)\nend\n"},
			[]string{"gamearch-review"}, []string{"gameloop-review"}},
		{"a block-compressed format in a renderer", []string{"src/tex.c\x00int f = VK_FORMAT_BC7_UNORM_BLOCK;\n", draws},
			[]string{"assetpipe-review"}, []string{"gfxassets-review"}},
		{"two art sources beside code that draws nothing", []string{"art/hero.blend", "art/tree.blend", "tools/pack.py\x00import json\n"},
			[]string{"assetpipe-review"}, []string{"code-review"}},
		{"two sprite files with nothing that draws frames", []string{"art/a.aseprite", "art/b.aseprite", "tools/pack.py\x00import json\n"},
			[]string{"animation-review", "assetpipe-review"}, []string{"code-review"}},
		{"a spectroscopy package with hyperfine constants and shaders", []string{
			"spectra/levels.py\x00# hyperfine structure constants\nimport numpy as np\ndef energy(F, hyperfine=True):\n    return 0.0\n",
			"viz/a.wgsl", "viz/b.wgsl", "viz/c.wgsl",
		}, []string{"bench-review", "gpubench-review"}, []string{"render-review"}},
		{"benchmark-like names that are not benchmarks", []string{"bench_notes.md", "workbench_test.go\x00package w\n", "testbench_test.go\x00package w\n", "go.mod\x00module w\n", "w.go\x00package w\n"},
			[]string{"bench-review"}, []string{"code-review"}},
		{"an engine shader in a test tree", []string{"project.godot", "tests/water.gdshader", "tool.py\x00import json\n"},
			[]string{"gpuperf-review"}, []string{"gamearch-review"}},
		{"a GPU texture in a fixture tree beside drawing code", []string{"tests/fixtures/rock.dds", draws},
			[]string{"gfxassets-review", "assetpipe-review"}, []string{"render-review"}},
		{"thirty .fs files beside a build system and no F# project", append(numbered(30, "src/s%02d.fs", ""), "CMakeLists.txt\x00project(s)\n", "src/main.c\x00int main(void) { return 0; }\n"),
			[]string{"buildspeed-review"}, []string{"code-review"}},
	}
	// Scene files named as tests are test scenes.
	for _, suffix := range []string{"Test", "Tests", "Spec", "Specs"} {
		cases = append(cases, struct {
			name            string
			files           []string
			absent, present []string
		}{"scene files named *" + suffix, append(numbered(3, "scenes/Level%d"+suffix+".tscn", ""), "tool.py\x00import json\n"),
			[]string{"gamearch-review", "gameloop-review"}, []string{"code-review"}})
	}
	// An engine project under any of these directories is a sample, a
	// template or a project the repository carries, not its own.
	for _, dir := range []string{"sample", "samples", "Samples~", "demo", "demos", "external", "extern", "template", "templates", "tests", "testdata", "fixtures", "examples"} {
		cases = append(cases, struct {
			name            string
			files           []string
			absent, present []string
		}{"an engine project under " + dir, []string{dir + "/Game/project.godot", "tool.py\x00import json\n"},
			[]string{"gamearch-review", "gameloop-review", "animation-review", "assetpipe-review", "render-review"}, []string{"code-review"}})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := map[string]string{}
			pool := append(slices.Clone(gamePerfPool), "doc-review")
			for _, s := range reviews(t, tree(t, c.files...), pool, prompt.Set{}) {
				got[s.Name] = s.Reason
			}
			for _, no := range c.absent {
				if got[no] != "" {
					t.Errorf("%s proposed %s: %s", c.name, no, got[no])
				}
			}
			for _, want := range c.present {
				if got[want] == "" {
					t.Errorf("%s did not propose %s; picks: %v", c.name, want, got)
				}
			}
		})
	}
}

// ruleStrength is what the rule with this reason makes of a set of signals.
func ruleStrength(t *testing.T, reason string, s signals) float64 {
	t.Helper()
	for _, r := range fastRules {
		if r.reason == reason {
			return r.when(s)
		}
	}
	t.Fatalf("no rule %q", reason)
	return 0
}

// A large build that nobody has edited inside the churn window is worth less
// than one that is being edited, and the build size counts the language that
// reached it: thirty C++ files, or two hundred Go files.
func TestFastSuggestWeighsABuildByItsChurn(t *testing.T) {
	const reason = "a large compiled source tree with a build system"
	for _, c := range []struct {
		name string
		ext  map[string]int
		hot  map[string]int
		want float64
	}{
		{"live C++", map[string]int{".cpp": 30}, map[string]int{".cpp": 1}, churnBonus},
		{"dormant C++", map[string]int{".cpp": 30}, map[string]int{".md": 1}, churnDormant},
		{"live Go", map[string]int{".go": 200}, map[string]int{".go": 1}, churnBonus},
		{"dormant Go beside live C++ it does not count", map[string]int{".go": 200, ".cpp": 3}, map[string]int{".cpp": 1}, churnDormant},
	} {
		s := signals{ext: c.ext, name: map[string]bool{"cmakelists.txt": true}, path: map[string]bool{}, mark: map[string]int{}, churn: true, hot: c.hot}
		if got := ruleStrength(t, reason, s); got != c.want {
			t.Errorf("%s: strength %v, want %v", c.name, got, c.want)
		}
	}
}

// gamePerfKinds are the mark kinds the game, graphics and machine-level
// performance rules read. Every needle of these kinds is held by a line of
// real code in TestGamePerfNeedlesMatchRealCode.
var gamePerfKinds = map[string]bool{
	"gpuapi": true, "gpuheader": true, "drawlib": true, "gputiming": true, "gputexture": true,
	"assetload": true, "assetimport": true, "simd": true, "window": true, "audiocallback": true,
	"gameengine": true, "gamesave": true, "gameloop": true, "pygame": true, "pygameplay": true,
	"netgame": true, "gamesocket": true, "skeletal": true, "benchmark": true, "gpublock": true,
	"unitytype": true,
}

// Every game and performance needle matches a line of the code it is meant to
// find, spelled the way that code spells it. A needle no line matches is dead
// (a typo, or a spelling real code does not use) and fails here, and every line
// records its kind through the whole table, boundaries included.
var gamePerfLines = []struct{ kind, line string }{
	{"gpuapi", "vkCmdDrawIndexed(cmd, count, 1, 0, 0, 0);"},
	{"gpuapi", "vkCmdBeginRenderPass(cmd, &info, VK_SUBPASS_CONTENTS_INLINE);"},
	{"gpuapi", "vkQueuePresentKHR(queue, &present);"},
	{"gpuapi", "vkCreateSwapchainKHR(device, &info, NULL, &swapchain);"},
	{"gpuapi", "ComPtr<IDXGISwapChain3> swapChain;"},
	{"gpuapi", "ComPtr<ID3D12GraphicsCommandList> commandList;"},
	{"gpuapi", "ComPtr<ID3D12GraphicsCommandList4> commandList;"},
	{"gpuapi", "ComPtr<ID3D11DeviceContext> context;"},
	{"gpuapi", "ComPtr<ID3D11DeviceContext1> context;"},
	{"gpuapi", "id<MTLRenderCommandEncoder> encoder = [buffer renderCommandEncoderWithDescriptor:pass];"},
	{"gpuapi", "MTLRenderPassDescriptor *pass = view.currentRenderPassDescriptor;"},
	{"gpuapi", "CAMetalLayer *layer = [CAMetalLayer layer];"},
	{"gpuapi", "class Renderer: NSObject, MTKViewDelegate {"},
	{"gpuapi", "SDL_GPURenderPass *pass = SDL_BeginGPURenderPass(cmd, &target, 1, NULL);"},
	{"gpuapi", "SDL_AcquireGPUSwapchainTexture(cmd, window, &texture, NULL, NULL);"},
	{"gpuapi", "function record(pass: GPURenderPassEncoder) { pass.draw(3); }"},
	{"gpuapi", "const context = canvas.getContext('webgpu');"},
	{"gpuapi", "let context: GPUCanvasContext;"},
	{"gpuapi", "const context = canvas.getContext(\"webgpu\");"},
	{"gpuapi", "const format = navigator.gpu.getPreferredCanvasFormat();"},
	{"gpuapi", "let surface: wgpu::Surface = instance.create_surface(&window)?;"},
	{"gpuapi", "let config = wgpu::SurfaceConfiguration { format, width, height, ..Default::default() };"},
	{"gpuapi", "bgfx::submit(0, program);"},
	{"gpuapi", "sg_begin_pass(&(sg_pass){ .swapchain = sglue_swapchain() });"},
	{"gpuapi", "GLuint vs = glCreateShader(GL_VERTEX_SHADER);"},
	{"gpuapi", "const shader = gl.createShader(gl.VERTEX_SHADER);"},
	{"gpuapi", "glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, tex, 0);"},
	{"gpuapi", "const char *fs = \"void main() { color = vec4(gl_FragCoord.xy / size, 0, 1); }\";"},
	{"gpuapi", "static const char *ps = \"float4 main(float4 p : SV_Position) : SV_Target { return 1; }\";"},
	{"gpuapi", "float4 main(float4 p : SV_Position) : SV_Target0 { return 1; }"},
	{"gpuapi", "#include <glad/glad.h>"},
	{"gpuapi", "#include <glad/gl.h>"},
	{"gpuapi", "#include <GL/glew.h>"},
	{"gpuapi", "#include <GL/gl.h>"},
	{"gpuapi", "#include <OpenGL/gl3.h>"},
	{"gpuapi", "#include <GLES2/gl2.h>"},
	{"gpuapi", "#include <GLES3/gl3.h>"},
	{"gpuapi", "import MetalKit"},
	{"gpuapi", "#import <MetalKit/MetalKit.h>"},
	{"gpuapi", "import static org.lwjgl.opengl.GL11.*;"},
	{"gpuapi", "glDrawArrays(GL_TRIANGLES, 0, 3);"},
	{"gpuapi", "glDrawArraysInstanced(GL_TRIANGLES, 0, 3, count);"},
	{"gpuapi", "glDrawElementsInstanced(GL_TRIANGLES, n, GL_UNSIGNED_INT, 0, count);"},
	{"gpuapi", "const pass = encoder.beginRenderPass(descriptor);"},
	{"gpuapi", "D3D11CreateDeviceAndSwapChain(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, 0, nullptr, 0, D3D11_SDK_VERSION, &sd, &sc, &dev, nullptr, &ctx);"},
	{"gpuapi", "DXGI_SWAP_CHAIN_DESC1 desc = {};"},
	{"gpuapi", "D3D11_INPUT_ELEMENT_DESC layout[] = {"},
	{"gpuapi", "D3D12_GRAPHICS_PIPELINE_STATE_DESC pso = {};"},
	{"gpuheader", "#include <vulkan/vulkan.h>"},
	{"gpuheader", "#include <vulkan/vulkan.hpp>"},
	{"gpuheader", "#include <d3d11.h>"},
	{"gpuheader", "#include <d3d12.h>"},
	{"gpuheader", "import static org.lwjgl.vulkan.VK10.*;"},
	{"gpuheader", "use ash::vk;"},
	{"drawlib", "SDL_RenderPresent(renderer);"},
	{"drawlib", "SDL_Renderer *renderer = SDL_CreateRenderer(window, NULL);"},
	{"drawlib", "use sdl2::render::{Canvas, Texture};"},
	{"drawlib", "use sdl3::render::Canvas;"},
	{"drawlib", "sf::RenderWindow window(sf::VideoMode({800, 600}), \"game\");"},
	{"drawlib", "const renderer = new THREE.WebGLRenderer({ antialias: true });"},
	{"drawlib", "const renderer = new WebGLRenderer({ canvas });"},
	{"drawlib", "import { WebGPURenderer } from 'three/webgpu';"},
	{"drawlib", "import { OrbitControls } from 'three/addons/controls/OrbitControls.js';"},
	{"drawlib", "import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js';"},
	{"drawlib", "import { Application, Sprite } from 'pixi.js';"},
	{"drawlib", "import { Engine, Scene } from '@babylonjs/core';"},
	{"drawlib", "const engine = new BABYLON.Engine(canvas, true);"},
	{"gputiming", "vkCmdWriteTimestamp2(cmd, VK_PIPELINE_STAGE_2_ALL_COMMANDS_BIT, pool, 0);"},
	{"gputiming", "info.queryType = VK_QUERY_TYPE_TIMESTAMP;"},
	{"gputiming", "info.queryType = VK_QUERY_TYPE_PIPELINE_STATISTICS;"},
	{"gputiming", "extensions.push_back(VK_KHR_PERFORMANCE_QUERY_EXTENSION_NAME);"},
	{"gputiming", "vkAcquireProfilingLockKHR(device, &info);"},
	{"gputiming", "list->EndQuery(heap, D3D12_QUERY_TYPE_TIMESTAMP, 0);"},
	{"gputiming", "glGetIntegerv(GL_GPU_DISJOINT_EXT, &disjoint);"},
	{"gputiming", "glQueryCounter(query, GL_TIMESTAMP);"},
	{"gputiming", "id<MTLCounterSampleBuffer> samples;"},
	{"gputiming", "encoder.resolveQuerySet(querySet, 0, 2, buffer, 0);"},
	{"gputiming", "cudaEventElapsedTime(&ms, start, stop);"},
	{"gputiming", "hipEventElapsedTime(&ms, start, stop);"},
	{"gputiming", "cuEventElapsedTime(&ms, start, stop);"},
	{"gputiming", "encoder.resolve_query_set(&queries, 0..2, &buffer, 0);"},
	{"gputiming", "required_features: wgpu::Features::TIMESTAMP_QUERY,"},
	{"gputiming", "glBeginQuery(GL_TIME_ELAPSED, query);"},
	{"gputiming", "desc.Query = D3D11_QUERY_TIMESTAMP_DISJOINT;"},
	{"gputiming", "let gpuTime = buffer.gpuEndTime - buffer.gpuStartTime"},
	{"gputiming", "start = torch.cuda.Event(enable_timing=True)"},
	{"gputexture", "vkCreateImage(device, &info, NULL, &image);"},
	{"gputexture", "SDL_GPUTexture *tex = SDL_CreateGPUTexture(device, &info);"},
	{"gpublock", "info.format = VK_FORMAT_BC7_UNORM_BLOCK;"},
	{"gpublock", "desc.Format = DXGI_FORMAT_BC7_UNORM;"},
	{"gpublock", "desc.pixelFormat = MTLPixelFormatBC7_RGBAUnorm;"},
	{"gpublock", "glCompressedTexImage2D(GL_TEXTURE_2D, 0, fmt, w, h, 0, size, data);"},
	{"gpublock", "ktxTexture2_CreateFromNamedFile(path, KTX_TEXTURE_CREATE_NO_FLAGS, &texture);"},
	{"assetload", "#include \"stb_image.h\""},
	{"assetload", "#include \"stb_truetype.h\""},
	{"assetload", "#include <ft2build.h>"},
	{"assetload", "#include \"cgltf.h\""},
	{"assetload", "tinygltf::Model model;"},
	{"assetload", "#include <assimp/Importer.hpp>"},
	{"assetload", "#include \"tiny_gltf.h\""},
	{"assetload", "use gltf::Gltf;"},
	{"assetload", "#include <fbxsdk.h>"},
	{"assetload", "#include \"ufbx.h\""},
	{"assetload", "#include <meshoptimizer.h>"},
	{"assetload", "const loader = new GLTFLoader();"},
	{"assetimport", "bpy.ops.export_scene.gltf(filepath=out)"},
	{"assetimport", "bpy.ops.export_mesh.stl(filepath=out)"},
	{"assetimport", "bpy.ops.wm.obj_export(filepath=out)"},
	{"assetimport", "bpy.ops.wm.usd_export(filepath=out)"},
	{"assetimport", "bpy.ops.wm.alembic_export(filepath=out)"},
	{"assetimport", "bpy.ops.wm.stl_export(filepath=out)"},
	{"assetimport", "bpy.ops.wm.ply_export(filepath=out)"},
	{"assetimport", "class TextureImport : AssetPostprocessor {"},
	{"assetimport", "public class LevelImporter : ScriptedImporter {"},
	{"assetimport", "extends EditorImportPlugin"},
	{"assetimport", "class UMeshFactory : public UFactory"},
	{"assetimport", "aseprite -b hero.aseprite --sheet hero.png --data hero.json"},
	{"assetimport", "TexturePacker --format json --data atlas.json sprites/"},
	{"assetimport", "npx gltf-transform optimize in.glb out.glb"},
	{"assetimport", "gltfpack -i scene.gltf -o scene.glb -cc"},
	{"assetimport", "toktx --t2 --encode uastc out.ktx2 in.png"},
	{"assetimport", "basisu -ktx2 -uastc albedo.png"},
	{"simd", "#include <immintrin.h>"},
	{"simd", "#include <xmmintrin.h>"},
	{"simd", "#include <emmintrin.h>"},
	{"simd", "#include <arm_neon.h>"},
	{"simd", "#include <arm_sve.h>"},
	{"simd", "#include <wasm_simd128.h>"},
	{"simd", "__m256 sum;"},
	{"simd", "__m256i lanes;"},
	{"simd", "sum = _mm256_setzero_ps();"},
	{"simd", "__m512i v;"},
	{"simd", "v = _mm512_loadu_si512(p);"},
	{"simd", "float32x4_t v;"},
	{"simd", "v = vld1q_f32(p);"},
	{"simd", "const V = @Vector(8, f32);"},
	{"simd", "return @reduce(.Add, v);"},
	{"simd", "const simd = std.simd;"},
	{"simd", "std::simd<float> v;"},
	{"simd", "std::experimental::simd<float> v;"},
	{"simd", "use core::arch::x86_64::*;"},
	{"simd", "use std::arch::x86_64::*;"},
	{"simd", "use core::arch::aarch64::*;"},
	{"simd", "use std::arch::aarch64::vaddq_f32;"},
	{"simd", "use core::arch::wasm32::*;"},
	{"simd", "use std::arch::wasm32::f32x4_add;"},
	{"simd", "#![feature(portable_simd)]"},
	{"simd", "using System.Runtime.Intrinsics;"},
	{"simd", "Vector128<float> v = Vector128.Create(1f);"},
	{"simd", "Vector256<int> v;"},
	{"simd", "if (__builtin_cpu_supports(\"avx2\")) {"},
	{"simd", "if is_x86_feature_detected!(\"avx2\") {"},
	{"simd", "#pragma omp simd reduction(+:sum)"},
	{"simd", "CFLAGS += -march=native\n"},
	{"simd", "CFLAGS := -mcpu=native -O2\n"},
	{"simd", "CFLAGS += -mavx2\n"},
	{"simd", "CFLAGS += -mfma\n"},
	{"simd", "CFLAGS += -msse4.2\n"},
	{"simd", "RUSTFLAGS=-C target-cpu=native\n"},
	{"simd", "GOAMD64=v3\n"},
	{"simd", "GOARM64=v8.0\n"},
	{"simd", "CFLAGS += -march=x86-64-v3\n"},
	{"simd", "CFLAGS += -march=armv8-a\n"},
	{"simd", "CPPFLAGS += -mavx512f\n"},
	{"simd", "RUSTFLAGS=\"-C target-cpu=native\" make\n"},
	{"simd", "#include <x86intrin.h>"},
	{"simd", "#include <smmintrin.h>"},
	{"simd", "#include <tmmintrin.h>"},
	{"simd", "#include <pmmintrin.h>"},
	{"simd", "#include <nmmintrin.h>"},
	{"simd", "#include <wmmintrin.h>"},
	{"simd", "__m128i lo;"},
	{"simd", "v = _mm_loadu_ps(p);"},
	{"simd", "_mm_storeu_ps(out, v);"},
	{"simd", "const auto k = _mm_set1_epi8(0x0f);"},
	{"simd", "acc = _mm_setzero_ps();"},
	{"simd", "acc = _mm_add_ps(acc, x);"},
	{"simd", "acc = _mm_mul_ps(acc, x);"},
	{"simd", "#include \"hwy/highway.h\""},
	{"simd", "#include <xsimd/xsimd.hpp>"},
	{"simd", "#include <simde/x86/avx2.h>"},
	{"simd", "#include <simde/arm/neon.h>"},
	{"simd", "if cpu.X86.HasAVX2 {"},
	{"simd", "if cpu.ARM64.HasASIMD {"},
	{"simd", "\tVMOVDQU (SI), Y0"},
	{"simd", "\tVMOVUPS (SI), Y0"},
	{"simd", "\tVMOVAPD (SI), Y0"},
	{"simd", "\tMOVUPS (SI), X0"},
	{"simd", "\tMOVUPD (SI), X0"},
	{"simd", "\tMOVOU (SI), X0"},
	{"simd", "\tMOVDQU (SI), X0"},
	{"simd", "\tPSHUFB X1, X0"},
	{"simd", "\tVPSHUFB Y1, Y0, Y0"},
	{"simd", "\"github.com/klauspost/cpuid/v2\""},
	{"simd", "\"golang.org/x/sys/cpu\""},
	{"simd", "if std::arch::is_aarch64_feature_detected!(\"neon\") {"},
	{"simd", "import jdk.incubator.vector.FloatVector;"},
	{"simd", "use wide::f32x8;"},
	{"simd", "CFLAGS += -march=native -O3"},
	{"simd", "cc -mcpu=native -o app main.c"},
	{"simd", "-march=x86-64-v3 -O2"},
	{"simd", "rustflags = [\"-C\", \"target-cpu=native\"]"},
	{"simd", "\"target-cpu=x86-64-v2\""},
	{"simd", "export GOAMD64=v3"},
	{"simd", "export GOAMD64 := v3"},
	{"simd", "GOARM64=v8.2"},
	{"simd", "export GOARM64 := v8.2"},
	{"simd", "GOAMD64:=v3\n"},
	{"simd", "GOAMD64 = v3\n"},
	{"simd", "GOAMD64 ?= v3\n"},
	{"simd", "GOAMD64 += v3\n"},
	{"simd", "GOARM64:=v8.2\n"},
	{"simd", "GOAMD64: v3\n"},
	{"simd", "#pragma GCC target(\"avx2,fma\")\n"},
	{"simd", "__attribute__((target(\"avx2\"))) float f(float *p){return p[0];}\n"},
	{"simd", "#[target_feature(enable = \"avx2\")]\nunsafe fn f() {}\n"},
	{"simd", "@setFloatMode(.Optimized);\n"},
	{"simd", "import simde/simde-common.h\n"},
	{"simd", "float16x8_t v;\n"},
	{"simd", "float64x2_t v;\n"},
	{"simd", "int8x16_t v;\n"},
	{"simd", "uint32x4_t v;\n"},
	{"simd", "GOARM64 = v8.2\n"},
	{"simd", "GOARM64 ?= v8.2\n"},
	{"simd", "GOARM64 += v8.2\n"},
	{"simd", "GOARM64: v8.2\n"},
	{"window", "#include <GLFW/glfw3.h>"},
	{"window", "#include <SDL3/SDL.h>"},
	{"window", "#include \"SDL.h\""},
	{"window", "use winit::event_loop::EventLoop;"},
	{"window", "glfwPollEvents();"},
	{"window", "while (SDL_PollEvent(&event)) {"},
	{"window", "SDL_GL_SwapWindow(window);"},
	{"window", "#include <SFML/Graphics.hpp>"},
	{"window", "#include <SFML/Window.hpp>"},
	{"window", "#include <allegro5/allegro.h>"},
	{"window", "use sdl2::event::Event;"},
	{"window", "use sdl3::event::Event;"},
	{"window", "import static org.lwjgl.glfw.GLFW.*;"},
	{"window", "\"github.com/go-gl/glfw/v3.3/glfw\""},
	{"window", "SDL_AppResult SDL_AppIterate(void *appstate) {"},
	{"window", "glfwSwapBuffers(window);"},
	{"audiocallback", "#include <portaudio.h>"},
	{"audiocallback", "class Synth : public juce::AudioProcessor {"},
	{"audiocallback", "#include \"miniaudio.h\""},
	{"audiocallback", "#include <jack/jack.h>"},
	{"audiocallback", "#include \"RtAudio.h\""},
	{"audiocallback", "use cpal::traits::{DeviceTrait, HostTrait};"},
	{"audiocallback", "class Noise extends AudioWorkletProcessor {"},
	{"audiocallback", "#include <clap/clap.h>"},
	{"audiocallback", "use nih_plug::prelude::*;"},
	{"audiocallback", "dev = SDL_OpenAudioDevice(NULL, 0, &want, &have, 0);"},
	{"audiocallback", "stream = SDL_OpenAudioDeviceStream(SDL_AUDIO_DEVICE_DEFAULT_PLAYBACK, &spec, callback, NULL);"},
	{"audiocallback", "AudioUnitRender(unit, flags, timestamp, 1, frames, list);"},
	{"audiocallback", "AAudioStreamBuilder_setDataCallback(builder, callback, user);"},
	{"audiocallback", "#include <oboe/Oboe.h>"},
	{"unitytype", "public class Player : MonoBehaviour {"},
	{"gameengine", "using UnityEngine;"},
	{"unitytype", "public class Item : ScriptableObject {"},
	{"unitytype", "DontDestroyOnLoad(gameObject);"},
	{"unitytype", "PlayerPrefs.SetInt(\"level\", 2);"},
	{"gameengine", "using Godot;"},
	{"gameengine", "UCLASS()"},
	{"gameengine", "class UMyGameInstance : public UGameInstance"},
	{"gameengine", "class AMyGameMode : public AGameModeBase"},
	{"gameengine", "class UMySave : public USaveGame"},
	{"gameengine", "function love.load()"},
	{"gameengine", "import com.badlogic.gdx.ApplicationAdapter;"},
	{"gameengine", "\"github.com/hajimehoshi/ebiten/v2\""},
	{"gameengine", "import 'package:flame/game.dart';"},
	{"gameengine", "use macroquad::prelude::*;"},
	{"gameengine", "use ggez::{Context, GameResult};"},
	{"gameengine", "using Microsoft.Xna.Framework;"},
	{"gameengine", "using MonoGame.Extended;"},
	{"gameengine", "use bevy::prelude::*;"},
	{"gameengine", "#include \"raylib.h\""},
	{"gameengine", "const game = new Phaser.Game(config);"},
	{"gameengine", "class Main extends Phaser.Scene {"},
	{"gameengine", "#include \"cocos2d.h\""},
	{"gameengine", "rl \"github.com/gen2brain/raylib-go/raylib\""},
	{"gameengine", "use raylib::prelude::*;"},
	{"gameengine", "import pyray as pr"},
	{"gameengine", "import com.jme3.app.SimpleApplication;"},
	{"gameengine", "import SpriteKit"},
	{"gameengine", "const rl = @import(\"raylib\");"},
	{"gameengine", "using Raylib_cs;"},
	{"gamesave", "void SaveGame(int slot)"},
	{"gamesave", "LoadGame(slot);"},
	{"gamesave", "UGameplayStatics::SaveGameToSlot(Save, Slot, 0);"},
	{"gamesave", "UGameplayStatics::LoadGameFromSlot(Slot, 0);"},
	{"gamesave", "def save_game(slot):"},
	{"gamesave", "def load_game(slot):"},
	{"gameloop", "void FixedUpdate() {"},
	{"gameloop", "func _physics_process(delta):"},
	{"gameloop", "public override void _PhysicsProcess(double delta)"},
	{"gameloop", "Engine.physics_ticks_per_second = 120"},
	{"gameloop", "Engine.max_physics_steps_per_frame = 8"},
	{"gameloop", "float step = Time.fixedDeltaTime;"},
	{"gameloop", "var dt = get_process_delta_time()"},
	{"gameloop", "float dt = Gdx.graphics.getDeltaTime();"},
	{"gameloop", "function love.update(dt)"},
	{"gameloop", "fn step(time: Res<Time<Fixed>>) {"},
	{"pygame", "clock = pygame.time.Clock()"},
	{"pygame", "screen = pygame.display.set_mode((640, 480))"},
	{"pygame", "pygame.display.flip()"},
	{"pygame", "screen = pg.display.set_mode((640, 480))"},
	{"pygame", "clock = pg.time.Clock()"},
	{"pygameplay", "if event.type == pygame.KEYDOWN:"},
	{"pygameplay", "keys = pygame.key.get_pressed()"},
	{"pygameplay", "class Player(pygame.sprite.Sprite):"},
	{"pygameplay", "if pygame.mouse.get_pressed()[0]:"},
	{"pygameplay", "if event.key == pygame.K_SPACE:"},
	{"pygameplay", "if event.type == pygame.MOUSEBUTTONDOWN:"},
	{"pygameplay", "if event.type == pygame.KEYUP:"},
	{"pygameplay", "hero = pygame.image.load('hero.png')"},
	{"pygameplay", "pygame.mixer.Sound('hit.wav').play()"},
	{"pygameplay", "stick = pygame.joystick.Joystick(0)"},
	{"pygameplay", "keys = pg.key.get_pressed()"},
	{"pygameplay", "class Hero(pg.sprite.Sprite):"},
	{"pygameplay", "if event.type == pg.KEYDOWN:"},
	{"pygameplay", "hero = pg.image.load('hero.png')"},
	{"netgame", "ENetHost *host = enet_host_create(&addr, 32, 2, 0, 0);"},
	{"netgame", "enet_peer_send(peer, 0, packet);"},
	{"netgame", "ISteamNetworkingSockets *sockets;"},
	{"netgame", "SteamNetworkingSockets()->CreateListenSocketIP(addr, 0, nullptr);"},
	{"netgame", "#include \"yojimbo.h\""},
	{"netgame", "netcode_client_create(address, &config, time);"},
	{"netgame", "#include \"RakNetTypes.h\""},
	{"netgame", "#include \"slikenet/peerinterface.h\""},
	{"netgame", "using LiteNetLib;"},
	{"netgame", "using Lidgren.Network;"},
	{"netgame", "using Riptide;"},
	{"netgame", "use renet::{RenetClient, RenetServer};"},
	{"netgame", "use bevy_replicon::prelude::*;"},
	{"netgame", "use lightyear::prelude::*;"},
	{"netgame", "use naia_client::Client;"},
	{"netgame", "import { Client } from 'colyseus.js';"},
	{"netgame", "import { Client } from '@heroiclabs/nakama-js';"},
	{"netgame", "#include \"ggponet.h\""},
	{"netgame", "use ggrs::{P2PSession, SessionBuilder};"},
	{"netgame", "use backroll::*;"},
	{"netgame", "DOREPLIFETIME(AHero, Health);"},
	{"netgame", "void AHero::GetLifetimeReplicatedProps(TArray<FLifetimeProperty>& Out) const"},
	{"netgame", "UPROPERTY(ReplicatedUsing = OnRep_Health)"},
	{"netgame", "UPROPERTY(Replicated)"},
	{"netgame", "var peer = ENetMultiplayerPeer.new()"},
	{"netgame", "@onready var sync: MultiplayerSynchronizer = $Sync"},
	{"netgame", "@onready var spawner: MultiplayerSpawner = $Spawner"},
	{"netgame", "var id = multiplayer.get_remote_sender_id()"},
	{"netgame", "int id = Multiplayer.GetRemoteSenderId();"},
	{"netgame", "using Unity.Netcode;"},
	{"netgame", "NetworkVariable<int> score = new();"},
	{"netgame", "[ServerRpc]"},
	{"netgame", "[ClientRpc]"},
	{"netgame", "[SyncVar] public int health;"},
	{"netgame", "using Mirror;"},
	{"netgame", "using FishNet.Object;"},
	{"netgame", "using Photon.Pun;"},
	{"netgame", "UFUNCTION(Server, Reliable)"},
	{"netgame", "UFUNCTION(Client, Reliable)"},
	{"netgame", "UFUNCTION(NetMulticast, Unreliable)"},
	{"gamesocket", "import { io } from 'socket.io-client';"},
	{"gamesocket", "const ws = new WebSocket(url);"},
	{"gamesocket", "const wss = new WebSocketServer({ port });"},
	{"gamesocket", "conn, err := net.ListenUDP(\"udp\", addr)"},
	{"gamesocket", "var client = new UdpClient(port);"},
	{"gamesocket", "var udp = PacketPeerUDP.new()"},
	{"gamesocket", "sendto(fd, buf, len, 0, (struct sockaddr *)&to, sizeof to);"},
	{"gamesocket", "recvfrom(fd, buf, sizeof buf, 0, NULL, NULL);"},
	{"gamesocket", "@rpc(\"any_peer\", \"call_local\")"},
	{"skeletal", "class UHeroAnim : public UAnimInstance {};"},
	{"skeletal", "UAnimMontage *AttackMontage;"},
	{"skeletal", "class UStepNotify : public UAnimNotify {};"},
	{"skeletal", "class UTrailNotify : public UAnimNotifyState {};"},
	{"skeletal", "AnimInstance->Montage_Play(AttackMontage);"},
	{"skeletal", "AnimInstance->OnMontageEnded.AddDynamic(this, &AHero::OnEnded);"},
	{"skeletal", "Mesh->VisibilityBasedAnimTickOption = EVisibilityBasedAnimTickOption::AlwaysTickPose;"},
	{"skeletal", "using RootMotion.FinalIK;"},
	{"skeletal", "animator.applyRootMotion = true;"},
	{"skeletal", "AnimatorStateInfo state;"},
	{"skeletal", "var playing = animator.GetCurrentAnimatorStateInfo(0);"},
	{"skeletal", "void OnAnimatorMove() {"},
	{"skeletal", "var playback = (AnimationNodeStateMachinePlayback)tree.Get(\"parameters/playback\");"},
	{"skeletal", "use bevy::animation::AnimationPlayer;"},
	{"skeletal", "const factory = dragonBones.PixiFactory.factory;"},
	{"skeletal", "const ibm = accessors[skin.inverseBindMatrices];"},
	{"skeletal", "ozz::animation::Skeleton skeleton;"},
	{"skeletal", "#include \"ozz/animation/runtime/skeleton.h\""},
	{"skeletal", "cgltf_animation *anim = &data->animations[0];"},
	{"skeletal", "const tinygltf::Animation &anim = model.animations[0];"},
	{"skeletal", "#include <spine/spine.h>"},
	{"skeletal", "spine::Skeleton *skeleton = new spine::Skeleton(data);"},
	{"skeletal", "spine::SkeletonData *data = json.readSkeletonDataFile(path);"},
	{"skeletal", "spine::AnimationState *state = new spine::AnimationState(stateData);"},
	{"skeletal", "spine::AnimationStateData *stateData;"},
	{"skeletal", "using Spine.Unity;"},
	{"skeletal", "import com.esotericsoftware.spine.Skeleton;"},
	{"skeletal", "import { Spine } from '@esotericsoftware/spine-pixi-v8';"},
	{"benchmark", "func BenchmarkParse(b *testing.B) {"},
	{"benchmark", "criterion_group!(benches, bench_parse);"},
	{"benchmark", "criterion_main!(benches);"},
	{"benchmark", "use criterion::{criterion_group, Criterion};"},
	{"benchmark", "#[bench]"},
	{"benchmark", "fn parse(b: &mut test::Bencher) {"},
	{"benchmark", "#include <benchmark/benchmark.h>"},
	{"benchmark", "static void BM_Parse(benchmark::State& state) {"},
	{"benchmark", "import org.openjdk.jmh.annotations.Benchmark;"},
	{"benchmark", "using BenchmarkDotNet.Attributes;"},
	{"benchmark", "benchmark::DoNotOptimize(result);"},
	{"benchmark", "ankerl::nanobench::doNotOptimizeAway(result);"},
	{"benchmark", "pytest_plugins = ['pytest_benchmark']"},
	{"benchmark", "session.install(\"pytest-benchmark\")"},
	{"benchmark", "@pytest.mark.benchmark(group=\"parse\")"},
	{"benchmark", "benchmark.pedantic(parse, args=(data,), rounds=100)"},
	{"benchmark", "def test_parse(benchmark):"},
	{"benchmark", "import http from 'k6/http';"},
	{"benchmark", "from locust import HttpUser, task"},
	{"benchmark", "#include <nanobench.h>"},
	{"benchmark", "import { bench, run } from 'mitata';"},
	{"benchmark", "import { Bench } from 'tinybench';"},
	{"benchmark", "hyperfine --warmup 3 './target/release/app input.txt'"},
	{"benchmark", "hyperfine './app a.txt' './app b.txt'"},
	{"benchmark", "hyperfine \"./app a.txt\""},
}

// Every game and performance needle matches a line of the code it is meant to
// find, spelled the way that code spells it, and is needed: some line of its
// kind matches it and no other needle of that kind, and a prefix needle has a
// line its whole-word form would miss. A needle no line matches is dead (a
// typo, or a spelling real code does not use), one whose every line another
// needle also matches is redundant, and both fail here; every line records its
// kind through the whole table, boundaries included.
func TestGamePerfNeedlesMatchRealCode(t *testing.T) {
	lines := gamePerfLines
	for _, l := range lines {
		if !gamePerfKinds[l.kind] {
			t.Fatalf("%q is filed under %q, which is not a game or performance kind", l.line, l.kind)
		}
		s := signals{mark: map[string]int{}}
		builtinMarks().scan(&s, []byte(l.line), kindSet{})
		if !s.anyMark(l.kind) {
			t.Errorf("%q does not record %s", l.line, l.kind)
		}
	}
	matches := func(m markEntry, l struct{ kind, line string }) bool {
		return l.kind == m.says && containsMark(asciiFold(nil, []byte(l.line)), m)
	}
	for i, m := range marks {
		if !gamePerfKinds[m.says] {
			continue
		}
		if !slices.ContainsFunc(lines, func(l struct{ kind, line string }) bool { return matches(m, l) }) {
			t.Errorf("%s needle %q matches no line of real code in this table", m.says, m.text)
			continue
		}
		if !slices.ContainsFunc(lines, func(l struct{ kind, line string }) bool {
			if !matches(m, l) {
				return false
			}
			for j, other := range marks {
				if j != i && matches(other, l) {
					return false
				}
			}
			return true
		}) {
			t.Errorf("%s needle %q matches no line that another %s needle does not match: it is redundant, or its own line is missing", m.says, m.text, m.says)
		}
		last := m.text[len(m.text)-1]
		if !m.right && identifierByte(last) && last != '_' {
			whole := m
			whole.right = true
			if !slices.ContainsFunc(lines, func(l struct{ kind, line string }) bool { return matches(m, l) && !matches(whole, l) }) {
				t.Errorf("%s prefix needle %q matches no line its whole-word form misses: the prefix is not needed, or its line is missing", m.says, m.text)
			}
		}
	}
}

// A level flag alone is SIMD evidence only at the path that ships it: the same
// flag in a testdata Makefile or a carried example's build file is data the
// repository reads, not the level its own binary ships at. A flagless Makefile
// (and prose naming native) marks nothing.
func TestSimdLevelFlagsOnlyAtShippingPaths(t *testing.T) {
	flag := "all:\n\tcc -march=native -O2 -o x main.c\n"
	for _, name := range []string{"Makefile", "meson.build", "build.ninja", "build.gradle"} {
		for _, dir := range []string{"testdata", "fixtures", "examples", "tests", "demo", "."} {
			root := tree(t, dir+"/"+name+"\x00"+flag, "main.c\x00int main(void) { return 0; }\n")
			s, err := scan(root, nil, func() time.Time { return frozenClock })
			if err != nil {
				t.Fatal(err)
			}
			if got, want := s.mark["simd"] > 0, dir == "."; got != want {
				t.Errorf("level flag in %s/%s: simd = %v, want %v", dir, name, got, want)
			}
		}
	}
	// A CI workflow env carries the level too (YAML `GOAMD64: v3`), so it
	// records simd at its shipping path and not under a test tree.
	{
		root := tree(t, ".github/workflows/ci.yml\x00jobs:\n  build:\n    env:\n      GOAMD64: v3\n", "main.go\x00package main\nfunc main(){}\n")
		s, err := scan(root, nil, func() time.Time { return frozenClock })
		if err != nil {
			t.Fatal(err)
		}
		if s.mark["simd"] == 0 {
			t.Error("level flag in a CI workflow recorded no simd")
		}
		root = tree(t, "testdata/.github/workflows/ci.yml\x00env:\n  GOAMD64: v3\n", "main.go\x00package main\nfunc main(){}\n")
		s, err = scan(root, nil, func() time.Time { return frozenClock })
		if err != nil {
			t.Fatal(err)
		}
		if s.mark["simd"] > 0 {
			t.Error("level flag under testdata/ CI workflow recorded simd")
		}
	}
	for _, f := range []string{
		"Makefile\x00all:\n\tcc -O2 -o x main.c\n",
		"Makefile\x00# built natively, at the shipped level\nall:\n\tcc -O2 -o x main.c\n",
	} {
		root := tree(t, f, "main.c\x00int main(void) { return 0; }\n")
		s, err := scan(root, nil, func() time.Time { return frozenClock })
		if err != nil {
			t.Fatal(err)
		}
		if s.mark["simd"] > 0 {
			t.Errorf("flagless or prose Makefile recorded simd: %q", f)
		}
	}
}

// A file in a test, fixture or carried tree is code the repository checks,
// reads or carries, so it establishes none of the program kinds, and every one
// of them is recorded from the same line outside such a tree; benchmark
// harnesses and GPU timing count in both. The set is spelled out here, so a
// kind dropped from programKinds fails rather than moving the expectation.
func TestProgramKindsStayOutOfTestTrees(t *testing.T) {
	countInTests := map[string]bool{"benchmark": true, "gputiming": true}
	seen := map[string]bool{}
	for _, l := range gamePerfLines {
		if seen[l.kind] {
			continue
		}
		seen[l.kind] = true
		for _, dir := range []string{"test", "tests", "spec", "specs", "__tests__", "testdata", "fixtures", "examples",
			"sample", "samples", "Samples~", "demo", "demos", "template", "templates", "external", "extern"} {
			root := tree(t, dir+"/case.c\x00"+l.line+"\n", "src/main.c\x00int main(void) { return 0; }\n")
			s, err := scan(root, nil, func() time.Time { return frozenClock })
			if err != nil {
				t.Fatal(err)
			}
			if got := s.mark[l.kind] > 0; got != countInTests[l.kind] {
				t.Errorf("%s under %s/: recorded %v, want %v (%q)", l.kind, dir, got, countInTests[l.kind], l.line)
			}
		}
		root := tree(t, "src/case.c\x00"+l.line+"\n")
		s, err := scan(root, nil, func() time.Time { return frozenClock })
		if err != nil {
			t.Fatal(err)
		}
		if s.mark[l.kind] == 0 {
			t.Errorf("%s is not recorded outside a test tree from %q", l.kind, l.line)
		}
	}
	for kind := range gamePerfKinds {
		if !seen[kind] {
			t.Errorf("no line of kind %s in gamePerfLines", kind)
		}
	}
}

// TestProgramKindsAllCarriedReuse is TestProgramKindsStayOutOfTestTrees'
// carried leg at the Review level for a SIMD tree: a tree whose every
// source sits in examples/ is its own program (the game-engine case),
// so simd counts there; beside a repository's own source the same
// carried intrinsics stay out. The simd pair rules make this count
// load-bearing: one carried _mm256_ file beside src/ must score the
// same as no SIMD at all, and the carried-only tree must score it
// (weights pinned by TestGamePerfRuleWeights, consumed by
// TestGamePerfNeedlesMatchRealCode).
func TestProgramKindsAllCarriedReuse(t *testing.T) {
	source := "src/main.c\x00int main(void) { return 0; }\n"
	intrin := "examples/demo/k.c\x00#include <immintrin.h>\nvoid f(void) { _mm256_setzero_ps(); }\n"
	for _, c := range []struct {
		name  string
		files []string
		want  bool
	}{
		{"carried SIMD beside own source", []string{source, intrin}, false},
		{"carried SIMD alone", []string{intrin}, true},
	} {
		root := tree(t, c.files...)
		s, err := scan(root, nil, func() time.Time { return frozenClock })
		if err != nil {
			t.Fatal(err)
		}
		if got := s.mark["simd"] > 0; got != c.want {
			t.Errorf("%s: simd = %v, want %v", c.name, got, c.want)
		}
	}
}

// containsMark searches an asciiFold head for one needle.
func containsMark(folded []byte, m markEntry) bool {
	for at := 0; ; at++ {
		i := bytes.Index(folded[at:], []byte(m.text))
		if i < 0 {
			return false
		}
		at += i
		if m.bounded(folded, at+len(m.text)) {
			return true
		}
	}
}

// The automaton records exactly the kinds a search per needle finds, each at
// most once a head, whatever the case of the text and the kinds it skips.
func FuzzMarkScanMatchesNeedleSearch(f *testing.F) {
	for _, head := range []string{
		"",
		"const res = await fetch(url);\n", // one needle, two kinds
		"fetch(", "myfetch(x)", "redis", "rediscover", "myredis", "redis1", "Redis.REDIS.",
		"_mm256_add_ps(a, b)", "x_mm256_add_ps(a, b)", "_mm_add_ps only\n",
		"UnityEngine MonoBehaviour gameObject transform Collider Rigidbody\n",
		strings.Repeat("_mm256_", 50), strings.Repeat("vkCreate", 50),
		"\x00\xff\x80fetch(\x00redis\xffcaf\xc3\xa9 CAF\xc3\x89 cafe\xcc\x81\n",
		strings.Repeat("a", 200) + "pytest_benchmark" + strings.Repeat("Z", 200),
	} {
		f.Add([]byte(head), false, false)
		f.Add([]byte(head), true, true)
	}
	for _, l := range gamePerfLines {
		f.Add([]byte(l.line), false, true)
	}
	table := builtinMarks()
	f.Fuzz(func(t *testing.T, head []byte, client, program bool) {
		if len(head) > peekBytes {
			return
		}
		var skip kindSet
		if client {
			skip = skip.union(table.client)
		}
		if program {
			skip = skip.union(table.program)
		}
		want, folded := map[string]int{}, asciiFold(nil, head)
		for _, m := range marks {
			if !(client && clientKinds[m.says] || program && programKinds[m.says]) && containsMark(folded, m) {
				want[m.says] = 1
			}
		}
		got := signals{mark: map[string]int{}}
		table.scan(&got, head, skip)
		if !maps.Equal(got.mark, want) {
			t.Fatalf("%q: recorded %v, want %v", head, got.mark, want)
		}
	})
}

// A kind one file settles is recorded once for the tree; a counted kind is
// recorded once per file, up to langMinFiles files.
func TestMarkScanCountsFiles(t *testing.T) {
	s := signals{mark: map[string]int{}}
	table, head := builtinMarks(), []byte("UnityEngine MonoBehaviour redis.Redis()\n")
	for i := range langMinFiles + 2 {
		table.scan(&s, head, table.program) // a test's head neither counts nor uses up the cap
		table.scan(&s, head, kindSet{})
		if got, want := s.mark["unitytype"], min(i+1, langMinFiles); got != want {
			t.Fatalf("after %d heads: unitytype = %d, want %d", i+1, got, want)
		}
		if got := s.mark["cache"]; got != 1 {
			t.Fatalf("after %d heads: cache = %d, want 1", i+1, got)
		}
	}
}

// The scan folds the text, never the needle, so a needle must be lowercase
// ASCII to be found at all.
func TestMarkNeedlesAreLowercaseASCII(t *testing.T) {
	for _, m := range marks {
		if m.text != strings.ToLower(m.text) || strings.ContainsFunc(m.text, func(r rune) bool { return r >= 0x80 }) {
			t.Errorf("%s needle %q can never match", m.says, m.text)
		}
	}
}

// Game and performance rule weights are pinned: weight orders the
// proposals, and a rule that moved from normal to strong would outrank the
// evidence it is meant to sit beneath.
func TestGamePerfRuleWeights(t *testing.T) {
	want := map[string]float64{
		"shader sources":                                                                weightStrong,
		"graphics API draw or present calls":                                            weightStrong,
		"a graphics API header beside a window library":                                 weightStrong,
		"a 3D or 2D drawing library":                                                    weightNormal,
		"engine shader sources beside a game engine project or engine code":             weightNormal,
		"GPU timestamp queries":                                                         weightStrong,
		"drawing code or shaders beside a benchmark suite":                              weightNormal,
		"a game engine project":                                                         weightNormal,
		"game engine or framework code":                                                 weightStrong,
		"a game engine or framework that draws the frame":                               weightNormal,
		"game save code beside game engine code, a frame loop or a window library":      weightNormal,
		"a fixed-step or frame loop":                                                    weightStrong,
		"a window library beside drawing code, shaders or a frame loop":                 weightNormal,
		"a multiplayer transport or replication library":                                weightStrong,
		"a multiplayer library beside a fixed-step or frame loop":                       weightNormal,
		"game code beside sockets or RPCs":                                              weightNormal,
		"skeletal animation or animation runtime code":                                  weightStrong,
		"sprite or skeletal animation files":                                            weightStrong,
		"native art sources":                                                            weightStrong,
		"an asset export script or import hook":                                         weightStrong,
		"GPU texture files beside something that draws frames":                          weightStrong,
		"texture creation or upload calls beside something that draws frames":           weightStrong,
		"GPU block-compressed texture formats":                                          weightStrong,
		"GPU block-compressed texture formats with nothing that draws frames":           weightNormal,
		"image, font or model loaders beside something that draws frames":               weightNormal,
		"SIMD intrinsics or vector types":                                               weightStrong,
		"a window or frame library beside a frame loop, drawing calls, shaders or SIMD": weightNormal,
		"an audio-callback library":                                                     weightNormal,
		"a large compiled source tree with a build system":                              weightNormal,
		"CI definitions or a pre-push or pre-commit hook beside a test suite":           weightWeak,
		"benchmarks": weightStrong,
	}
	pool := map[string]bool{}
	for _, name := range gamePerfPool {
		pool[name] = name != "code-review"
	}
	for _, r := range fastRules {
		ours := slices.ContainsFunc(r.reviews, func(name string) bool { return pool[name] })
		w, pinned := want[r.reason]
		switch {
		case ours && !pinned:
			t.Errorf("rule %q proposes a game or performance review and its weight is not pinned here", r.reason)
		case pinned && r.weight != w:
			t.Errorf("rule %q weighs %v, want %v", r.reason, r.weight, w)
		}
		delete(want, r.reason)
	}
	for reason := range want {
		t.Errorf("no rule %q", reason)
	}
}

// An empty directory justifies nothing, and says so by proposing nothing
// rather than falling back to everything.
func TestFastSuggestProposesNothingForAnEmptyTree(t *testing.T) {
	suggestHome(t)
	if got := reviews(t, t.TempDir(), []string{"code-review", "sec-review"}, prompt.Set{}); len(got) != 0 {
		t.Fatalf("an empty tree produced %v", got)
	}
}

// The walk stays out of dependency and build directories: what npm downloaded
// says nothing about the project under review.
func TestFastSuggestIgnoresVendoredTrees(t *testing.T) {
	dir := tree(t, "node_modules/react/index.tsx", "vendor/lib/thing.c", "README.md")
	var names []string
	for _, s := range reviews(t, dir, []string{"ux-review", "resource-review", "doc-review"}, prompt.Set{}) {
		names = append(names, s.Name)
	}
	if strings.Contains(strings.Join(names, ","), "ux-review") ||
		strings.Contains(strings.Join(names, ","), "resource-review") {
		t.Fatalf("vendored files drove the suggestion: %v", names)
	}
	// Only the README is outside the vendored trees, so it is the one signal
	// that has to survive: without it an empty proposal would pass.
	if !slices.Contains(names, "doc-review") {
		t.Fatalf("a tree with a README proposed %v, want doc-review", names)
	}
}

// Presence is not proportion: one stylesheet in a Go repository is not a
// frontend, and used to light up five frontend reviews.
func TestFastSuggestWeighsHowMuchOfATreeAThingIs(t *testing.T) {
	var files []string
	for i := range 30 {
		files = append(files, filepath.Join("internal", "pkg", "f"+string(rune('a'+i))+".go"))
	}
	files = append(files, "docs/theme.css")
	pool := []string{"code-review", "ux-review", "a11y-review", "webperf-review"}

	var names []string
	for _, s := range reviews(t, tree(t, files...), pool, prompt.Set{}) {
		names = append(names, s.Name)
		if strings.HasPrefix(s.Name, "ux") || strings.HasPrefix(s.Name, "a11y") ||
			strings.HasPrefix(s.Name, "webperf") {
			t.Fatalf("one .css file proposed %s (%s)", s.Name, s.Reason)
		}
	}
	// The absence checks pass on an empty proposal, so pin the one the Go
	// files alone must justify.
	if !slices.Contains(names, "code-review") {
		t.Fatalf("30 .go files proposed %v, want code-review", names)
	}
}

// Every default spelling of a file counts, a directory counts as one, and a
// name two tools share needs a second sign.
func TestFastSuggestKnowsTheFilesOfEachTool(t *testing.T) {
	for _, c := range []struct {
		name          string
		files         []string
		review, wants string // wants is part of the reason; empty when nothing proposes review
	}{
		{"Spring configuration", []string{"pom.xml", "src/main/java/App.java", "src/main/resources/application.yaml"}, "gitops-review", ""},
		{"Argo CD beside a chart", []string{"apps/web/application.yaml", "apps/web/Chart.yaml"}, "gitops-review", "GitOps"},
		{"Argo CD beside an overlay", []string{"application.yaml", "overlays/prod/kustomization.yaml"}, "gitops-review", "GitOps"},
		{"Argo CD application set", []string{"applicationset.yaml"}, "gitops-review", "GitOps"},
		{"Debian packaging", []string{"main.c", "debian/control", "debian/rules"}, "release-review", "packaged or released"},
		{"long compose name", []string{"docker-compose.yaml"}, "infra-review", "compose file"},
		{"OpenAPI yml", []string{"openapi.yml"}, "api-review", "API description"},
		{"Swagger json", []string{"docs/swagger.json"}, "api-review", "API description"},
		{"Swagger yml", []string{"docs/swagger.yml"}, "api-review", "API description"},
		{"C++ by its third extension", []string{"a.cxx"}, "perf-review", "compiled code"},
		{"GNU make runner", []string{"README.md", "sum.py\x00def add(a,b): return a+b\n", "GNUmakefile\x00test:\n\tpytest\n"}, "tdd-review", "test runner"},
	} {
		got := reasonOf(reviews(t, tree(t, c.files...), []string{c.review}, prompt.Set{}), c.review)
		if c.wants == "" && got != "" || !strings.Contains(got, c.wants) {
			t.Errorf("%s: %s's evidence was %q, want %q", c.name, c.review, got, c.wants)
		}
	}
}

// Missing docs and source-tree tests justify coverage work. Missing tests or
// CI do not imply input parsing, release contracts, or specifications.
func TestFastSuggestReadsWhatIsMissing(t *testing.T) {
	pool := []string{"test-review", "doc-review", "build-review", "code-review", "fuzz-review", "release-review", "specs-review", "dst-review"}
	dir := tree(t, "main.go", "internal/app/app.go", "Makefile")
	got := map[string]string{}
	for _, s := range reviews(t, dir, pool, prompt.Set{}) {
		got[s.Name] = s.Reason
	}
	for _, want := range []string{"doc-review", "build-review", "test-review"} {
		if got[want] == "" {
			t.Errorf("%s was not proposed for a tree that has none of it", want)
		}
	}
	if !strings.Contains(got["doc-review"], "no documentation") {
		t.Errorf("doc-review's evidence was %q, which does not name the absence", got["doc-review"])
	}
	for _, no := range []string{"fuzz-review", "release-review", "specs-review", "dst-review"} {
		if got[no] != "" {
			t.Errorf("missing tests/CI proposed %s: %s", no, got[no])
		}
	}
}

// A test class beside no test directory is still a test suite, and a document
// under specs/ is none.
func TestFastSuggestKnowsTestsByTheirClassName(t *testing.T) {
	for _, c := range []struct {
		files  []string
		reason string
	}{
		{[]string{"MyApp/Calculator.cs", "MyApp.Tests/CalculatorTests.cs"}, "a test suite"},
		{[]string{"src/Cart.scala", "src/CartSpec.scala"}, "a test suite"},
		{[]string{"src/Cart.java", "docs/specs/cart.md"}, "no tests"},
		{[]string{"src/Cart.java", "docs/CartTest.md"}, "no tests"},
	} {
		got := reasonOf(reviews(t, tree(t, c.files...), []string{"test-review"}, prompt.Set{}), "test-review")
		if !strings.Contains(got, c.reason) {
			t.Errorf("%v: test-review's evidence was %q, want %q", c.files, got, c.reason)
		}
	}
}

// TDD needs a production path, contract evidence, and an existing way to run
// its regression test. Test-shaped names and dependency mentions are not enough.
func TestFastSuggestTDDNeedsRunnableProduction(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  bool
	}{
		{"native Go without tests", []string{"go.mod\x00module example.org/sum\n", "sum.go\x00package sum\nfunc Add(a, b int) int { return a + b }\n", "README.md\x00Add returns the sum."}, true},
		{"Go without contract", []string{"go.mod\x00module example.org/sum\n", "sum.go\x00package sum\nfunc Add(a, b int) int { return a + b }\n"}, false},
		{"test-only Go", []string{"go.mod\x00module example.org/tests\n", "sum_test.go\x00package sum\nimport \"testing\"\nfunc TestSum(t *testing.T) { t.Fatal(1+2) }", "README.md"}, false},
		{"Go fixture", []string{"go.mod", "testdata/sum.go\x00package sum\nfunc Add(a, b int) int { return a + b }\n", "README.md"}, false},
		{"Go comment", []string{"go.mod", "sum.go\x00// package sum\n// func Add(a, b int) int { return a + b }\n", "README.md"}, false},
		{"native Rust", []string{"Cargo.toml\x00[package]\nname = \"sum\"\n", "src/lib.rs\x00pub fn add(a: i32, b: i32) -> i32 { a + b }", "README.md"}, true},
		{"Python unittest", []string{"sum.py\x00def add(a,b): return a+b\n", "tests/test_sum.py\x00import unittest\nclass SumTest(unittest.TestCase):\n    def test_add(self): self.assertEqual(1+2, 3)"}, true},
		{"Python without runner", []string{"sum.py\x00def add(a,b): return a+b\n", "README.md", "tests/README.md"}, false},
		{"commented import", []string{"sum.py\x00def add(a,b): return a+b\n", "README.md", "tests/test_sum.py\x00# import pytest\n"}, false},
		{"configured pytest", []string{"sum.py\x00def add(a,b): return a+b\n", "README.md", "pyproject.toml\x00[tool.pytest.ini_options]\ntestpaths = [\"tests\"]"}, true},
		{"configured JavaScript", []string{"sum.js\x00export function add(a,b) { return a+b; }", "README.md", "package.json\x00{\"scripts\":{\"test\":\"vitest run\"}}"}, true},
		{"echoed command", []string{"sum.js\x00export function add(a,b) { return a+b; }", "README.md", "package.json\x00{\"scripts\":{\"test\":\"echo node --test\"}}"}, false},
		{"dependency only", []string{"sum.js\x00export function add(a,b) { return a+b; }", "README.md", "package.json\x00{\"devDependencies\":{\"vitest\":\"1.0.0\"}}"}, false},
		{"fixture import", []string{"sum.py\x00def add(a,b): return a+b\n", "README.md", "testdata/test_sum.py\x00import pytest\n"}, false},
		{"fixture config", []string{"sum.py\x00def add(a,b): return a+b\n", "README.md", "fixtures/pyproject.toml\x00[tool.pytest.ini_options]\n"}, false},
		{"fixture Go module", []string{"sum.go\x00package sum\nfunc Add(a,b int) int { return a+b }", "README.md", "testdata/go.mod\x00module example.org/fixture\n"}, false},
		{"application test flag", []string{"sum.js\x00export function add(a,b) { return a+b; }", "README.md", "package.json\x00{\"scripts\":{\"test\":\"node app.js --test\"}}"}, false},
		{"ordinary test suffix", []string{"go.mod\x00module example.org/sum\n", "latest.go\x00package sum\nfunc Add(a,b int) int { return a+b }", "README.md"}, true},
		{"Makefile runner", []string{"sum.py\x00def add(a,b): return a+b\n", "README.md", "Makefile\x00test:\n\tpython3 -m unittest discover\n"}, true},
		{"commented Makefile runner", []string{"sum.py\x00def add(a,b): return a+b\n", "README.md", "Makefile\x00# test:\n#\tpython3 -m unittest discover\n"}, false},
		{"test-only JavaScript", []string{"tests/sum.test.js\x00import {test, expect} from \"vitest\";\ntest(\"sum\", () => expect(1+2).toBe(3));", "README.md"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := reviews(t, tree(t, c.files...), []string{"tdd-review"}, prompt.Set{})
			wantNames := []string{}
			if c.want {
				wantNames = []string{"tdd-review"}
			}
			if got := pickedNames(got); !slices.Equal(got, wantNames) {
				t.Fatalf("TDD picks = %v, want %v; picks: %v", got, wantNames, got)
			}
		})
	}
}

func TestFastSuggestSeparatesReviewSubjects(t *testing.T) {
	pool := []string{"code-review", "perfectionism-review", "agentrules-review", "prompt-review", "skills-review", "container-review", "pkg-review", "infra-review", "cli-review", "ux-review", "api-review", "fuzz-review", "numerics-review", "specs-review"}
	cases := []struct {
		name                string
		files, want, absent []string
	}{
		{"instructions", []string{"AGENTS.md"}, []string{"agentrules-review"}, []string{"prompt-review", "skills-review", "code-review", "perfectionism-review"}},
		{"Gemini instructions", []string{"GEMINI.md"}, []string{"agentrules-review"}, []string{"prompt-review", "skills-review"}},
		{"Cursor rules", []string{".cursor/rules/style.mdc"}, []string{"agentrules-review"}, []string{"prompt-review", "skills-review"}},
		{"Windsurf rules", []string{".windsurf/rules/style.md"}, []string{"agentrules-review"}, []string{"prompt-review", "skills-review"}},
		{"Devin rules", []string{".devin/rules/style.md"}, []string{"agentrules-review"}, []string{"prompt-review", "skills-review"}},
		{"Copilot instructions", []string{".github/instructions/go.instructions.md"}, []string{"agentrules-review"}, []string{"prompt-review", "skills-review"}},
		{"skill", []string{".claude/skills/example/SKILL.md"}, []string{"skills-review"}, []string{"agentrules-review", "prompt-review", "perfectionism-review"}},
		{"image", []string{"Dockerfile"}, []string{"pkg-review", "infra-review"}, []string{"container-review"}},
		{"CLI", []string{"main.py\x00import argparse\np = argparse.ArgumentParser()\n"}, []string{"cli-review", "perfectionism-review"}, []string{"ux-review", "fuzz-review", "numerics-review"}},
		{"HTTP client", []string{"main.go\x00package main\nimport \"net/http\"\nfunc main(){ http.Get(\"https://example.invalid\") }\n"}, []string{"code-review"}, []string{"api-review"}},
		{"C utility", []string{"main.c\x00int main(void) { return 0; }\n"}, []string{"code-review", "perfectionism-review"}, []string{"fuzz-review", "numerics-review", "specs-review"}},
		{"specification", []string{"docs/adr/ADR-001-storage.md"}, []string{"specs-review"}, []string{"code-review", "perfectionism-review"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := map[string]bool{}
			for _, p := range reviews(t, tree(t, c.files...), pool, prompt.Set{}) {
				got[p.Name] = true
			}
			for _, n := range c.want {
				if !got[n] {
					t.Errorf("missing %s", n)
				}
			}
			for _, n := range c.absent {
				if got[n] {
					t.Errorf("unrelated %s selected", n)
				}
			}
		})
	}
}

func TestFastSuggestIgnoresTrackedDependenciesAndToolchains(t *testing.T) {
	if !gitx.Available() {
		t.Skip("git required")
	}
	dir := tree(t, "main.go\x00package main\n",
		"vendor/copy/client.py\x00import fastapi\nimport anthropic\n",
		"third-party/copy/source.c\x00malloc(10);\n",
		"MSVC1500/include/windows.h\x00CreateThread();\n",
		".scratch/example.ts\x00import express from 'express';\n")
	commitAll(t, dir, "2026-03-01T12:00:00Z")
	pool := []string{"code-review", "api-review", "llm-review", "resource-review", "concurrency-review"}
	got := reviews(t, dir, pool, prompt.Set{})
	if len(got) != 1 || got[0].Name != "code-review" {
		t.Fatalf("tracked dependencies drove suggestions: %+v", got)
	}
}

func TestFastSuggestReadsPackageMetadata(t *testing.T) {
	dir := tree(t, "src/lib.py\x00def f(): pass\n", "setup.cfg\x00[metadata]\nname=example\n", "pyproject.toml\x00[project]\nname='example'\nversion = '1.0'\n[build-system]\nrequires=['setuptools']\n")
	got := map[string]bool{}
	for _, p := range reviews(t, dir, []string{"release-review", "pkg-review", "config-review"}, prompt.Set{}) {
		got[p.Name] = true
	}
	if !got["release-review"] || !got["pkg-review"] || got["config-review"] {
		t.Fatalf("package metadata was misclassified: %v", got)
	}
}

func TestFastSuggestUsesImportDeclarations(t *testing.T) {
	cases := []struct {
		name, file, want string
		absent           []string
	}{
		{"Go framework alias", "main.go\x00package main\nimport server \"github.com/gin-gonic/gin\"\nfunc main() {", "api-review", nil},
		{"Python framework", "main.py\x00from fastapi import FastAPI\napp = FastAPI()\n", "api-review", nil},
		{"JavaScript framework", "main.js\x00import { Hono } from 'hono';\nconst app = new Hono();\n", "api-review", nil},
		{"CommonJS provider", "main.js\x00const sdk = require('@anthropic-ai/sdk');\n", "llm-review", nil},
		{"Rust framework", "main.rs\x00use axum::{Router, routing};\n", "api-review", nil},
		{"Rust framework behind a tab", "main.rs\x00use\tactix_web;\n", "api-review", nil},
		{"Python cache alias", "main.py\x00import os, redis as cache_client\n", "cache-review", nil},
		{"Go comment", "main.go\x00package main\n// import \"github.com/gin-gonic/gin\"\n", "code-review", []string{"api-review"}},
		{"Python docstring", "main.py\x00\"\"\"Example only:\nimport openai\nfrom flask import Flask\n\"\"\"\nprint('hello')\n", "code-review", []string{"api-review", "llm-review"}},
		{"JavaScript comment", "main.js\x00/* Example only:\nimport openai from 'openai';\n*/\nconst text = 'anthropic';\n", "code-review", []string{"llm-review"}},
		{"Type-only framework", "main.ts\x00import type { Request } from 'express';\nexport type Input = Request;\n", "code-review", []string{"api-review"}},
	}
	pool := []string{"code-review", "api-review", "llm-review", "cache-review"}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := map[string]bool{}
			for _, p := range reviews(t, tree(t, c.file), pool, prompt.Set{}) {
				got[p.Name] = true
			}
			if !got[c.want] {
				t.Errorf("missing %s", c.want)
			}
			for _, n := range c.absent {
				if got[n] {
					t.Errorf("non-import evidence proposed %s", n)
				}
			}
		})
	}
}

func TestFastSuggestSeparatesPackageFieldsFromImplementation(t *testing.T) {
	cases := []struct {
		name, manifest string
		want, absent   []string
	}{
		{"dependency declarations", `{"description":"fastapi redis openai","dependencies":{"openai":"1","redis":"1","fastify":"1"}}`, []string{"deps-review"}, []string{"api-review", "llm-review", "cache-review", "release-review", "sdk-review"}},
		{"public exports", `{"version":"1.2.3","exports":{".":"./src/index.js"},"files":["src"],"bin":{"tool":"./src/cli.js"}}`, []string{"sdk-review", "pkg-review", "release-review", "cli-review"}, []string{"api-review", "llm-review"}},
		{"legacy type entry", `{"typings":"./index.d.ts"}`, []string{"sdk-review"}, []string{"cli-review"}},
		{"private package", `{"private":true,"types":"./src/index.d.ts","exports":{".":"./src/index.js"}}`, nil, []string{"sdk-review", "release-review"}},
		{"nested examples", `{"examples":{"version":"1","types":"T","exports":"example","files":["example"]}}`, nil, []string{"sdk-review", "pkg-review", "release-review"}},
		{"invalid target types", `{"exports":false,"bin":42}`, nil, []string{"sdk-review", "cli-review"}},
		{"truncated JSON", `{"version":"1","exports":{".":`, nil, []string{"sdk-review", "pkg-review", "release-review"}},
	}
	pool := []string{"deps-review", "sdk-review", "pkg-review", "release-review", "cli-review", "api-review", "llm-review", "cache-review"}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := map[string]bool{}
			for _, p := range reviews(t, tree(t, "package.json\x00"+c.manifest), pool, prompt.Set{}) {
				got[p.Name] = true
			}
			for _, n := range c.want {
				if !got[n] {
					t.Errorf("missing %s", n)
				}
			}
			for _, n := range c.absent {
				if got[n] {
					t.Errorf("unrelated %s selected", n)
				}
			}
		})
	}
}

func TestFastSuggestDistinguishesArtifactVersionsFromLocalVariables(t *testing.T) {
	for _, c := range []struct {
		file string
		want bool
	}{
		{"main.go\x00package main\nvar version = \"dev\"\nfunc main() {", true},
		{"main.go\x00package main\nfunc main() { version := \"1.0\"; _ = version }\n", false},
		{"main.go\x00package main\n// const version = \"1.0\"\n", false},
		{"main_test.go\x00package main\nconst version = \"1.0\"\n", false},
		{"version.py\x00__version__ = '1.2.3'\n", true},
		{"main.py\x00def f():\n    version = '1.2.3'\n", false},
		{"version.ts\x00export const VERSION = '1.2.3';\n", true},
	} {
		got := reviews(t, tree(t, c.file), []string{"release-review"}, prompt.Set{})
		wantNames := []string{}
		if c.want {
			wantNames = []string{"release-review"}
		}
		if got := pickedNames(got); !slices.Equal(got, wantNames) {
			t.Errorf("%q: release picks = %v, want %v", c.file, got, wantNames)
		}
	}
}

func TestFastSuggestRecognizesImportableGoLibraryInterfaces(t *testing.T) {
	for _, c := range []struct {
		file string
		want bool
	}{
		{"client.go\x00package client\nfunc NewClient() {}\n", true},
		{"main.go\x00package main\nfunc Run() {}\n", false},
		{"internal/client/client.go\x00package client\nfunc NewClient() {}\n", false},
		{"client_test.go\x00package client\nfunc NewFixture() {}\n", false},
		{"client.go\x00package client\n// func NewClient() {}\nfunc local() {}\n", false},
	} {
		got := reviews(t, tree(t, c.file), []string{"sdk-review"}, prompt.Set{})
		wantNames := []string{}
		if c.want {
			wantNames = []string{"sdk-review"}
		}
		if got := pickedNames(got); !slices.Equal(got, wantNames) {
			t.Errorf("%q: SDK picks = %v, want %v", c.file, got, wantNames)
		}
	}
	// A library-shaped path and a library-shaped entry point are two
	// separate facts, and the rule takes either the declared mark or both of
	// them. Each half on its own is not the rule.
	for _, c := range []struct {
		files []string
		want  bool
	}{
		{[]string{"pkg/setup.py\x00from setuptools import setup\n"}, true},
		{[]string{"pkg/thing.go\x00package pkg\nfunc Run() {}\n"}, false},
		{[]string{"src/pkg/lib.rs\x00pub fn new_client() {}\n"}, true},
		{[]string{"src/setup.py\x00import os\n"}, false},
	} {
		got := reviews(t, tree(t, c.files...), []string{"sdk-review"}, prompt.Set{})
		wantNames := []string{}
		if c.want {
			wantNames = []string{"sdk-review"}
		}
		if got := pickedNames(got); !slices.Equal(got, wantNames) {
			t.Errorf("%v: SDK picks = %v, want %v", c.files, got, wantNames)
		}
	}
}

func TestDeclaredMarksStayLiteralBesideStructuredSignals(t *testing.T) {
	dir := tree(t, "main.go\x00package main\nimport \"github.com/gin-gonic/gin\"\n", "package.json\x00{\"description\":\"rediscover modules\"}\n")
	promptDir := t.TempDir()
	for name, body := range map[string]string{
		"literal-http-review.md":  "Signals: mark:http\n\nInspect literal http.\n",
		"literal-redis-review.md": "Signals: mark:redis\n\nInspect literal redis.\n",
	} {
		if err := os.WriteFile(filepath.Join(promptDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set := discover(t, promptDir)
	got := reviews(t, dir, []string{"literal-http-review", "literal-redis-review"}, set)
	if len(got) != 1 || got[0].Name != "literal-redis-review" {
		t.Fatalf("structured subjects replaced literal signals: %+v", got)
	}
}

// A review draws more reasons than reasonsShown, and the printed line is the
// only explanation it gets, so it has to lead with the evidence worth most
// rather than whichever rule the table reached first.
func TestFastSuggestLeadsWithTheStrongestEvidence(t *testing.T) {
	pool := []string{"db-review", "test-review", "doc-review", "build-review", "code-review"}
	dir := tree(t,
		"go.mod\x00module x\n",
		"main.go\x00import \"database/sql\"\n",
		"main_test.go\x00package main\n",
	)
	reason := reasonOf(reviews(t, dir, pool, prompt.Set{}), "db-review")
	if reason == "" {
		t.Fatal("db-review was not proposed for a tree that opens a database")
	}
	if !strings.HasPrefix(reason, "database access in the source") {
		t.Errorf("db-review's evidence was %q, which does not lead with the strong rule", reason)
	}
}

// Directory names are a guess about a codebase; what it imports is a fact.
func TestFastSuggestReadsInsideFiles(t *testing.T) {
	pool := []string{
		"code-review", "concurrency-review", "db-review", "time-review",
		"o11y-review", "cache-review", "llm-review", "idempotency-review",
	}
	dir := tree(t,
		"svc/worker.py\x00import asyncio\nfrom sqlalchemy import text\nimport redis\n",
		"svc/clock.py\x00from datetime import datetime\nx = datetime.now()\n",
		"svc/obs.py\x00from prometheus_client import Counter\n",
		"svc/agent.py\x00import anthropic\n",
		"svc/queue.py\x00def retry(): ...\n# idempotency key\n",
	)
	got := map[string]bool{}
	for _, s := range reviews(t, dir, pool, prompt.Set{}) {
		got[s.Name] = true
	}
	for _, want := range []string{
		"concurrency-review", "db-review", "time-review",
		"o11y-review", "cache-review", "llm-review", "idempotency-review",
	} {
		if !got[want] {
			t.Errorf("%s was not proposed for source that plainly calls it", want)
		}
	}
}

// A project's own review is unreachable through the built-in rules, which know
// only built-in names. Declaring signals is how it becomes suggestable.
func TestFastSuggestHonorsSignalsAPromptDeclares(t *testing.T) {
	dir := tree(t, "src/main.zig", "build.zig")
	promptDir := t.TempDir()
	body := "You are a Zig reviewer.\n\nSignals: ext:.zig, name:build.zig\n\nYour goal is to review Zig.\n"
	if err := os.WriteFile(filepath.Join(promptDir, "zig-idiomatic-review.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	set := discover(t, promptDir)

	reason := reasonOf(reviews(t, dir, []string{"zig-idiomatic-review"}, set), "zig-idiomatic-review")
	if reason == "" {
		t.Fatal("a review that declared its own signals was not proposed")
	}
	if !strings.Contains(reason, "ext:.zig") {
		t.Errorf("evidence was %q, which does not name the signal that matched", reason)
	}
}

// `mark:` is documented as "a substring found near the top of a source file",
// and the example both docs/RUNS.md and prompt.Signals give is `mark:comptime`.
// It could not work: peek only ever recorded the built-in table's category
// labels, so a declared value matched only by colliding with one of those, and
// `comptime` is not one. A review declaring it was silently unreachable
// through --suggest-agent gauntlet, which is the one way a project's own
// prompt gets proposed at all.
func TestFastSuggestFindsASubstringAReviewDeclares(t *testing.T) {
	dir := tree(t, "src/main.zig\x00const std = @import(\"std\");\n\ncomptime {}\n")
	promptDir := t.TempDir()
	body := "Signals: mark:comptime\n\nYour goal is to review comptime code.\n"
	if err := os.WriteFile(filepath.Join(promptDir, "comptime-review.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	set := discover(t, promptDir)

	reason := reasonOf(reviews(t, dir, []string{"comptime-review"}, set), "comptime-review")
	if reason == "" {
		t.Fatal("a review declaring mark:comptime was not proposed for a tree containing it")
	}
	if !strings.Contains(reason, "mark:comptime") {
		t.Errorf("evidence was %q, which does not name the signal that matched", reason)
	}
}

// The control: a declared substring the tree does not carry proposes nothing.
// Without this, a suggester that matched every declared mark would pass the
// test above and be no better than the bug.
func TestFastSuggestIgnoresASubstringTheTreeLacks(t *testing.T) {
	dir := tree(t, "src/main.zig\x00const std = @import(\"std\");\n")
	promptDir := t.TempDir()
	body := "Signals: mark:comptime\n\nYour goal is to review comptime code.\n"
	if err := os.WriteFile(filepath.Join(promptDir, "comptime-review.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	set := discover(t, promptDir)
	got := reviews(t, dir, []string{"comptime-review"}, set)
	// The loop below is vacuous if the fixture is broken (undiscovered
	// prompt, empty pool): a suggester that proposed nothing for every
	// tree would pass it. Pin the whole negative outcome here, and the
	// positive control in TestFastSuggestFindsASubstringAReviewDeclares
	// pins the same fixture proposing the review once the mark is present.
	if len(got) != 0 {
		t.Fatalf("a tree without the declared mark proposed %+v, want nothing", got)
	}
	for _, s := range got {
		if s.Name == "comptime-review" && strings.Contains(s.Reason, "mark:comptime") {
			t.Fatalf("claimed a mark the tree does not carry: %q", s.Reason)
		}
	}
}

// Declared literals are searched beside the built-in table, in their own
// namespace, and only the first declaredMarkMax of them.
func TestDeclaredMarksAreBoundedAndNamespaced(t *testing.T) {
	root := tree(t, "main.py\x00import redis\n# m000 m001 m199 Comptime\n")
	declared := []string{"redis", "comptime"}
	for i := range declaredMarkMax * 2 {
		declared = append(declared, fmt.Sprintf("m%03d", i))
	}
	s, err := scan(root, declared, func() time.Time { return frozenClock })
	if err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]int{
		"cache": 1, "mark:redis": 1, "mark:comptime": 1, "mark:m000": 1, "mark:m001": 1, "mark:m002": 0, "mark:m199": 0,
		"redis": 0, "comptime": 0,
	} {
		if got := s.mark[kind]; got != want {
			t.Errorf("%s = %d, want %d", kind, got, want)
		}
	}
	if !slices.Contains(declared, "redis") {
		t.Error("the scan changed the caller's list")
	}
}

func TestBuiltinMarksRespectIdentifiers(t *testing.T) {
	cases := []struct {
		head, kind string
		want       bool
	}{
		{"plugin.addArg(\"-I\")", "http", false},
		{"origin.host", "http", false},
		{"plugin.addArg(); gin.Default()", "http", true},
		{"http.HandleFunc(\"/\", handler)", "http", true},
		{"http.ListenAndServeTLS(addr, cert, key, handler)", "http", true},
		{"rediscover cached details", "cache", false},
		{"import redis\nredis.Redis()", "cache", true},
		{"this function recurses", "tui", false},
		{"#include <ncurses.h>", "tui", true},
		{"line = file.readline()", "tui", false},
		{"from rich.console import Console", "tui", false},
		{"from rich.live import Live", "tui", true},
		{"readline.createInterface({input: process.stdin})", "tui", true},
		{"from psycopg2 import connect", "sql", true},
		{"CreateWindowExW(...)", "gui", true},
		{"pthread_create(...)", "concurrent", true},
		{"await Promise.allSettled(tasks)", "concurrent", true},
		{"redish redis; redis.Redis()", "cache", true},
		{"红redis", "cache", false},
	}
	for _, c := range cases {
		s := signals{mark: map[string]int{}}
		h := headScan{s: &s, declared: []string{"redis"}}
		builtinMarks().scan(&s, []byte(c.head), kindSet{})
		h.findDeclared([]byte(c.head))
		if got := s.anyMark(c.kind); got != c.want {
			t.Errorf("%q: %s = %v, want %v", c.head, c.kind, got, c.want)
		}
		if strings.Contains(strings.ToLower(c.head), "redis") && !s.anyMark("mark:redis") {
			t.Errorf("declared literal redis did not match %q", c.head)
		}
	}
}

// A declared mark is stored NFC+lower. File contents are not: macOS editors
// write NFD, and asciiFold leaves non-ASCII capitals alone. Every spelling of
// the same word in a source head must still match the signal.
func TestFastSuggestMatchesDeclaredMarkSpelling(t *testing.T) {
	for _, spelling := range []struct{ head, what string }{
		{"cafe\u0301", "an NFD spelling of café"},
		{"CAFÉ", "CAFÉ"},
	} {
		t.Run(spelling.what, func(t *testing.T) {
			dir := tree(t, "src/main.go\x00package main\n// "+spelling.head+" notes\n")
			promptDir := t.TempDir()
			body := "Signals: mark:caf\u00e9\n\nYour goal is to review café notes.\n"
			if err := os.WriteFile(filepath.Join(promptDir, "cafe-review.md"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			set := discover(t, promptDir)

			reason := reasonOf(reviews(t, dir, []string{"cafe-review"}, set), "cafe-review")
			if reason == "" {
				t.Fatalf("%s in a source file never matched mark:café", spelling.what)
			}
			if !strings.Contains(reason, "mark:café") {
				t.Errorf("evidence was %q, which does not name the mark that matched", reason)
			}
		})
	}
}

// A macOS tree hands out NFD filenames while an author types NFC into the
// Signals: line of a prompt. Both sides are stored NFC (record normalizes
// what it receives, prompt.Signals normalizes what the author declared), so
// the same word spelled in two forms still matches.
func TestFastSuggestMatchesSignalsAcrossNormalizationForms(t *testing.T) {
	suggestHome(t)
	dir := t.TempDir()
	nfd := "cafe\u0301-notes.md" // decomposed é, as a Mac filesystem spells it
	if norm.NFC.String(nfd) == nfd {
		t.Fatal("fixture is not decomposed; it proves nothing")
	}
	if err := os.WriteFile(filepath.Join(dir, nfd), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	promptDir := t.TempDir()
	body := "Signals: name:caf\u00e9-notes.md\n\nYour goal is to review caf\u00e9 notes.\n"
	if err := os.WriteFile(filepath.Join(promptDir, "cafe-review.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	set := discover(t, promptDir)

	reason := reasonOf(reviews(t, dir, []string{"cafe-review"}, set), "cafe-review")
	if reason == "" {
		t.Fatal("an NFD filename never matched its NFC-declared signal")
	}
	if !strings.Contains(reason, "name:") {
		t.Errorf("evidence was %q, which does not name the signal that matched", reason)
	}
}

// The decomposed capital I a macOS filesystem hands out and the composed "İ"
// an author types are one letter. Lowercasing the decomposed form leaves a
// combining dot that no composition removes, so a key folded from one spelling
// used to miss a signal declared with the other, and one directory was stored
// as two.
func TestFoldKeyEquatesDecomposedCapitalI(t *testing.T) {
	nfd := "I\u0307\u015f" // "İş": capital I plus combining dot, then s-cedilla
	nfc := norm.NFC.String(nfd)
	if nfc == nfd {
		t.Fatal("fixture is not decomposed; it proves nothing")
	}
	if got, want := foldKey(nfd), foldKey(nfc); got != want {
		t.Fatalf("foldKey(%q) = %q, foldKey(%q) = %q; one letter stored as two keys", nfd, got, nfc, want)
	}

	dir := tree(t, nfd+"/main.go\x00package main\n")
	promptDir := t.TempDir()
	body := "Signals: path:" + nfc + "\n\nYour goal is to review the İş directory.\n"
	if err := os.WriteFile(filepath.Join(promptDir, "is-review.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	set := discover(t, promptDir)

	reason := reasonOf(reviews(t, dir, []string{"is-review"}, set), "is-review")
	if reason == "" {
		t.Fatal("a directory named with a decomposed capital I never matched the composed path signal")
	}
}
func TestFastSuggestLearnsFromPastRunsInThisDirectory(t *testing.T) {
	dir := tree(t, "main.go", "main_test.go")
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	writeHistory(t, home, dir, "sec-review", 4, 0)
	writeHistory(t, home, dir, "test-review", 4, 4)

	var order []string
	for _, s := range reviews(t, dir, []string{"sec-review", "test-review", "code-review"}, prompt.Set{}) {
		order = append(order, s.Name)
	}
	if len(order) == 0 || order[0] != "test-review" {
		t.Errorf("the review that keeps finding work here did not rank first: %v", order)
	}
	if len(order) == 0 || order[len(order)-1] != "sec-review" {
		t.Errorf("the review that never changes anything here did not rank last: %v", order)
	}
}

// writeHistory fakes runs in a GAUNTLET_HOME: n finished reviews in dir, of
// which changed left lines behind.
func writeHistory(t *testing.T, home, dir, review string, n, changed int) {
	t.Helper()
	runs := filepath.Join(home, "runs", "2026-01-01")
	if err := os.MkdirAll(runs, 0o755); err != nil {
		t.Fatal(err)
	}
	index, err := os.OpenFile(filepath.Join(home, "index.jsonl"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	for i := range n {
		runID := "20260101T00000" + string(rune('0'+i)) + "Z-" + review[:3]
		path := filepath.Join(runs, runID+".jsonl")
		ev := map[string]any{"ev": "review_end", "dir": dir, "review": review, "status": "ok"}
		if i < changed {
			ev["ins"], ev["del"] = 10, 2
		}
		line, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		row, err := json.Marshal(map[string]any{"run_id": runID, "path": path, "dirs": []string{dir}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := index.Write(append(row, '\n')); err != nil {
			t.Fatal(err)
		}
	}
}

// The content peek reads at most peekMaxFiles heads, so which files those
// are is part of the suggestion: the git listing's order and a filesystem
// walk's order name different first files for one tree, and a seeded
// replay on a second machine must not propose a different set for the
// same tree and seed. peek sorts once, so the budget is spent on the
// same files whichever listing answered.
func TestScanPeekBudgetSpendsOnSortedPaths(t *testing.T) {
	dir := t.TempDir()
	// More admissible heads than the budget, named so collation order puts
	// the HTTP file first (a-http.go) and the budget files last (z*.go):
	// spending the budget in listing order (reversed here by creation
	// order on a walk) reads only z* files and misses it.
	for i := range peekMaxFiles {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("z%04d.go", i)), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a-http.go"), []byte("package x\nhttp.HandleFunc(\"/\", handler)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := scan(dir, nil, func() time.Time { return frozenClock })
	if err != nil {
		t.Fatal(err)
	}
	if s.mark["http"] == 0 {
		t.Fatal("peek budget missed the collation-first HTTP file")
	}
}

func TestPeekBudgetSpendsOnSortedPaths(t *testing.T) {
	dir := t.TempDir()
	for i := range peekMaxFiles {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("z%04d.go", i)), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a-http.go"), []byte("package x\nhttp.HandleFunc(\"/\", handler)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Budget spent in input order: a-http.go last, past peekMaxFiles.
	paths := make([]string, 0, peekMaxFiles+1)
	for i := range peekMaxFiles {
		paths = append(paths, fmt.Sprintf("z%04d.go", i))
	}
	paths = append(paths, "a-http.go")
	in := signals{mark: map[string]int{}}
	if err := peek(dir, paths, &in, nil); err != nil {
		t.Fatal(err)
	}
	if in.mark["http"] == 0 {
		t.Fatal("peek budget missed the collation-first HTTP file when fed reversed order")
	}
}

// peek reads heads from the reviewed tree. A symlink, a FIFO, or a path that
// walks out of it must not contribute marks, and must not block the scan.
func TestPeekStaysInsideTheTree(t *testing.T) {
	dir := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.go")
	if err := os.WriteFile(outside, []byte("package x\nhttp.HandleFunc(\"/\", handler)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "http.go"), []byte("package main\nhttp.HandleFunc(\"/\", handler)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	in := signals{mark: map[string]int{}}
	if err := peek(dir, []string{"http.go"}, &in, nil); err != nil {
		t.Fatalf("peek on a readable tree: %v", err)
	}
	if in.mark["http"] == 0 {
		t.Fatal("peek missed an in-tree HTTP handler")
	}

	if err := os.Symlink(outside, filepath.Join(dir, "evil.go")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.go"), 0o644); err != nil {
		t.Skipf("fifo unavailable: %v", err)
	}

	s := signals{mark: map[string]int{}}
	escape := filepath.Join("..", filepath.Base(outsideDir), "secret.go")
	done := make(chan struct{})
	go func() {
		if err := peek(dir, []string{"main.go", "evil.go", "pipe.go", escape}, &s, nil); err != nil {
			t.Errorf("peek on a readable tree: %v", err)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("peek blocked on a fifo or an escaping path")
	}
	if s.mark["http"] > 0 {
		t.Fatal("peek followed a symlink or escaped the tree")
	}
}

// A head that fills peekBytes can end inside a multi-byte rune. Trimming that
// tail keeps every consumer of the head decoding the same text: a split rune
// at byte peekBytes must not reach the JSON decoder as an invalid escape, the
// line scanners as U+FFFD, and the byte marks as raw lead bytes.
func TestHeadTextDropsSplitRune(t *testing.T) {
	cases := []struct {
		name string
		head []byte
		want int
	}{
		{"split two-byte rune", append(bytesRepeat(peekBytes-1), 0xC3), peekBytes - 1},
		{"split three-byte rune", append(bytesRepeat(peekBytes-2), 0xE2, 0x82), peekBytes - 2},
		{"complete rune at the edge", append(bytesRepeat(peekBytes-2), 0xC3, 0xA9), peekBytes},
		{"lone invalid byte kept", append(bytesRepeat(peekBytes-1), 0xFF), peekBytes},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := headText(c.head)
			if len(got) != c.want {
				t.Fatalf("headText length = %d, want %d", len(got), c.want)
			}
		})
	}
	short := []byte{'a', 0xC3}
	if got := headText(short); len(got) != len(short) {
		t.Fatalf("short head trimmed to %d bytes, want untouched %d", len(got), len(short))
	}
}

func bytesRepeat(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'a'
	}
	return b
}

// record's ancestor walk fills path from a backward LastIndexByte scan:
// the full lowered path, every ancestor prefix, every ancestor base, and
// "/" for an absolute path; name holds only the file's base. The forward
// reference below builds the same sets one ancestor at a time. A walk that
// stops a level early, skips the root, or records a suffix instead of the
// prefix drops an ancestor a rule can ask for (bench/, tests/, charts/),
// so every key is compared here, not only the two the shipped summary
// asks, with the destination pre-filled with noise record must keep.
func TestRecordAncestorsMatchForwardWalk(t *testing.T) {
	cases := []string{
		"main.go",
		"bench/x.go",
		"a/b/c/d.go",
		"TestData/Tests/x.go",
		"/abs/path/x.go",
	}
	for _, rel := range cases {
		lower := foldKey(rel)
		wantPath := map[string]bool{lower: true, "stale": true}
		wantName := map[string]bool{path.Base(lower): true, "stale.go": true}
		for dir := path.Dir(lower); dir != "."; dir = path.Dir(dir) {
			wantPath[dir] = true
			wantPath[path.Base(dir)] = true
			if dir == "/" {
				break
			}
		}
		s := signals{
			ext:  map[string]int{},
			name: map[string]bool{"stale.go": true},
			path: map[string]bool{"stale": true},
			mark: map[string]int{},
			own:  map[string]int{},
		}
		record(&s, rel)
		if !maps.Equal(s.path, wantPath) {
			t.Errorf("record(%q): path = %v, want %v", rel, sortedBoolKeys(s.path), sortedBoolKeys(wantPath))
		}
		if !maps.Equal(s.name, wantName) {
			t.Errorf("record(%q): name = %v, want %v", rel, sortedBoolKeys(s.name), sortedBoolKeys(wantName))
		}
	}
}

func sortedBoolKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// A tree that cannot be listed is a failure the operator has to hear about.
// Reporting it as an empty tree is worse than reporting nothing: the file
// rules then find nothing, the caller's "no review matched anything in this
// tree" reads as a verdict on the code, and the one thing the operator could
// do about it, looking at the path, is never named.
func TestFastSuggestReportsATreeItCannotRead(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-a-tree")
	if _, err := Reviews(missing, []string{"code-review"}, prompt.Set{}, func() time.Time { return frozenClock }); err == nil {
		t.Fatal("a tree that cannot be listed was reported as one with nothing in it")
	}
}

// An index that cannot be read is a failure the operator has to hear about:
// every review then weighs as untried here, and the suggester re-proposes the
// ones that keep finishing without changing a line. The file evidence still
// stands, so the picks come back beside the error rather than instead of it.
func TestFastSuggestReportsAJournalItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a 0000 file anyway, so the failure cannot be provoked here")
	}
	dir := tree(t, "main.go\x00package main\n// bcrypt database/sql unsafe.Pointer exec.Command\n")
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	// An index nobody can read: the shape a state tree another account owns,
	// or one a crashed run left half-written, takes.
	if err := os.WriteFile(filepath.Join(home, "index.jsonl"), nil, 0o000); err != nil {
		t.Fatal(err)
	}

	picked, err := Reviews(dir, []string{"sec-review"}, prompt.Set{}, func() time.Time { return frozenClock })
	if err == nil {
		t.Fatal("an unreadable journal was swallowed")
	}
	if len(picked) == 0 {
		t.Fatal("the tree evidence was thrown away with the journal")
	}
	if picked[0].Weight != 1 {
		t.Fatalf("an incomplete read proposed %d passes, want one", picked[0].Weight)
	}
}

// A vendored update is not work on the language it is written in: the listing
// leaves those files out, so the churn read has to as well.
func TestScanChurnLeavesOutSkippedDirectories(t *testing.T) {
	if !gitx.Available() {
		t.Skip("git is required to read churn")
	}
	dir := tree(t, "main.go\x00package main\n", "vendor/lib/a.c\x00int a;\n", "sub/Third_Party/b.cpp\x00int b;\n", "build.c\x00int c;\n")
	commit := commitAll(t, dir, "2026-03-01T12:00:00Z")
	s, err := scan(dir, nil, func() time.Time { return commit.Add(time.Hour) })
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{".go": 1, ".c": 1}; !s.churn || !maps.Equal(s.hot, want) {
		t.Fatalf("churn = %v, hot = %v, want %v", s.churn, s.hot, want)
	}
}

// The head budget goes to the paths fuzzy.Sort puts first, whatever order the
// listing came in and however far past the budget it runs.
func TestFirstSortedMatchesSort(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	names := []string{"Makefile", "a.go", "A.go", "ä.go", "b_test.go", "_x.py", "z.c", "Zed.cs", "é.rs"}
	for _, total := range []int{0, 1, 7, 8, 9, 100, 1000} {
		var paths []string
		for i := range total {
			paths = append(paths, fmt.Sprintf("%c%d/%s", 'a'+random.IntN(26), i, names[random.IntN(len(names))]))
		}
		for _, order := range []string{"bytes", "reversed", "random"} {
			switch order {
			case "bytes":
				slices.Sort(paths)
			case "reversed":
				slices.Reverse(paths)
			default:
				random.Shuffle(len(paths), func(i, j int) { paths[i], paths[j] = paths[j], paths[i] })
			}
			want := slices.Clone(paths)
			fuzzy.Sort(want)
			got := firstSorted(slices.Clone(paths), 4)
			if len(got) < min(4, total) || !slices.Equal(got, want[:len(got)]) {
				t.Fatalf("%d paths in %s order: first %q, want %q", total, order, got, want[:min(4, total)])
			}
		}
	}
}

// Files that cannot be read or are empty spend no budget, so a tree with many
// of them ahead of its code still has that code read.
func TestPeekReadsPastEmptyFiles(t *testing.T) {
	dir := tree(t)
	var paths []string
	for i := range 2*2*peekMaxFiles + 1 {
		paths = append(paths, fmt.Sprintf("missing/%05d.go", i))
	}
	if err := os.WriteFile(filepath.Join(dir, "zz.go"), []byte("package x\n// http.ListenAndServe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := freshSignals()
	if err := peek(dir, append(paths, "zz.go"), &s, nil); err != nil {
		t.Fatal(err)
	}
	if s.mark["http"] == 0 {
		t.Fatal("the one readable head past the first slice of the order was never read")
	}
}

// TestScanChurnWindowReadsTheInjectedClock pins the property the cutoff exists
// for: the same tree scanned under two different clocks sees the history the
// caller asked for, not whatever git thinks is recent. The window reaches back
// from the clock, so a clock a day past the commit still counts it and a clock
// a year past it does not, and only a cutoff the caller computed can answer
// both.
func TestScanChurnWindowReadsTheInjectedClock(t *testing.T) {
	if !gitx.Available() {
		t.Skip("git is required to read churn")
	}
	dir := tree(t, "main.go\x00package main\n")
	commit := commitAll(t, dir, "2026-03-01T12:00:00Z")

	after, err := scan(dir, nil, func() time.Time { return commit.Add(24 * time.Hour) })
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if !after.churn {
		t.Fatal("a commit a day old is not churn")
	}
	// The window reaches back from the clock, so a clock a year past the
	// commit puts its cutoff beyond it and the history reads as dormant.
	before, err := scan(dir, nil, func() time.Time { return commit.Add(365 * 24 * time.Hour) })
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if before.churn {
		t.Fatal("a commit a year before the clock's window is still churn")
	}
}

// The churn read is reported in the zone the read used. ChangedSince hands git
// the cutoff as cutoff.UTC().Format(RFC3339), so a message rendering it in the
// host's own zone names a different day than the one git was asked about on
// every run whose clock is not UTC: at 00:30 in Europe/Warsaw the operator is
// told the window started 2025-10-17 while the log reads back from
// 2025-10-16T23:30:00Z, and a zone further east (Pacific/Kiritimati) names the
// wrong day the other way.
func TestScanChurnErrorNamesTheWindowInUTC(t *testing.T) {
	if !gitx.Available() {
		t.Skip("git is required to read churn")
	}
	// An uncommitted tree: git ls-files answers, so the scan reaches the
	// churn read, and git log has no commit to answer with. That is the
	// failure whose message carries the cutoff.
	dir := tree(t, "main.go\x00package main\n")

	// HEAD on a branch that holds no commit. ls-files reads the index and
	// answers regardless, so listTree still hands back a repo handle, and
	// git log is the read that fails.
	init := exec.Command("git", "init", "-q", "-b", "main")
	init.Dir = dir
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/absent\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A zone an hour ahead of UTC, so its local date and the UTC date of the
	// same instant differ. 2026-01-15 00:30 in Europe/Warsaw is
	// 2026-01-14T23:30:00Z, and the 90-day window puts the cutoff a day
	// earlier again.
	warsaw, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Skipf("no zone database: %v", err)
	}
	now := time.Date(2026, 1, 15, 0, 30, 0, 0, warsaw)
	cutoff := now.Add(-churnWindow)
	local := cutoff.Format(time.DateOnly)
	want := cutoff.UTC().Format(time.DateOnly)
	if local == want {
		t.Skip("this zone's cutoff falls on the same day as its UTC reading")
	}

	_, err = scan(dir, nil, func() time.Time { return now })
	if err == nil {
		t.Fatal("an unreadable history was reported as a dormant tree")
	}
	if !strings.Contains(err.Error(), "since "+want+":") {
		t.Fatalf("churn error %q does not name the window in UTC (%s)", err, want)
	}
	if strings.Contains(err.Error(), "since "+local+":") {
		t.Fatalf("churn error %q names the local day %s, not the UTC one %s", err, local, want)
	}
}

// commitAll makes the tree's single commit carry a stated date, so the test
// decides where the churn window's edge falls rather than when it happens to
// run.
func commitAll(t *testing.T, dir, date string) time.Time {
	t.Helper()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "test@example.invalid")
	git("config", "user.name", "test")
	git("add", "-A")
	cmd := exec.Command("git", "commit", "-qm", "init")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
	at, err := time.Parse(time.RFC3339, date)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// Repeats follow independent evidence, not the number of matching files.
// Past clean runs and incomplete scans must not spend extra passes.
func TestFastSuggestPassWeights(t *testing.T) {
	cases := []struct {
		name, body                  string
		runs, changed, copies, want int
	}{
		{"basic source", "package main\n", 0, 0, 1, 1},
		{"one implemented subject", "package main\n// bcrypt\n", 0, 0, 1, 2},
		{"same subject in many files", "package main\n// bcrypt\n", 0, 0, 20, 2},
		{"several security-sensitive subjects", "package main\n// bcrypt database/sql unsafe.Pointer exec.Command\n", 0, 0, 1, 3},
		{"compound evidence", "package main\n// bcrypt database/sql unsafe.Pointer\n", 0, 0, 1, 2},
		{"productive history", "package main\n// bcrypt database/sql unsafe.Pointer\n", 3, 3, 1, 3},
		{"unproductive history", "package main\n// bcrypt database/sql unsafe.Pointer exec.Command\n", 3, 0, 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := make([]string, c.copies)
			for i := range files {
				files[i] = fmt.Sprintf("part%d.go\x00%s", i, c.body)
			}
			dir := tree(t, files...)
			if c.runs > 0 {
				home := t.TempDir()
				t.Setenv("GAUNTLET_HOME", home)
				writeHistory(t, home, dir, "sec-review", c.runs, c.changed)
			}
			got := reviews(t, dir, []string{"sec-review"}, prompt.Set{})
			if len(got) != 1 || got[0].Weight != c.want {
				t.Fatalf("picks %+v, want one security review with %d passes", got, c.want)
			}
		})
	}

	t.Run("failed churn read", func(t *testing.T) {
		if !gitx.Available() {
			t.Skip("git is required to provoke an unborn branch")
		}
		dir := tree(t, "main.go\x00package main\n// bcrypt database/sql unsafe.Pointer exec.Command\n")
		cmd := exec.Command("git", "init", "-q", "-b", "main")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v: %s", err, out)
		}
		got, err := Reviews(dir, []string{"sec-review"}, prompt.Set{}, func() time.Time { return frozenClock })
		if err == nil || len(got) != 1 || got[0].Weight != 1 {
			t.Fatalf("failed churn read returned %+v, %v; want one pass plus the read error", got, err)
		}
	})
}

// TestScoreAtLeastExactDecimalBoundaries pins the float64 sums that land a
// hair below a cutoff their exact decimal value reaches: 0.5 x3 + 0.3 x5 is
// 2.9999999999999996 in float64, and 0.5 x3 + 0.3 + 2.5 + 0.6 x2 + 2.5 is
// 7.999999999999999. Both must count as reaching 3 and 8, and a score a
// thousandth below a cutoff must not.
func TestScoreAtLeastExactDecimalBoundaries(t *testing.T) {
	sum := func(points ...float64) float64 {
		s := 0.0
		for _, v := range points {
			s += v
		}
		return s
	}
	// The sort reads the same thousandths: a clean 3.0 must tie with the
	// dirty exact 3.0 below (2.9999999999999996), not outrank it, or the
	// pool-rank tie-break never orders two equal scores.
	dirtyThree := sum(weightWeak, weightWeak, weightWeak,
		weightWeak*churnDormant, weightWeak*churnDormant, weightWeak*churnDormant,
		weightWeak*churnDormant, weightWeak*churnDormant)
	out := []scored{
		{name: "later-review", score: 3.0},
		{name: "earlier-review", score: dirtyThree},
	}
	sortScored(out, map[string]int{"earlier-review": 0, "later-review": 1})
	if out[0].name != "earlier-review" || out[1].name != "later-review" {
		t.Fatalf("sorted order = %v, %v; want the earlier-ranked exact 3.0 first", out[0].name, out[1].name)
	}
	three := sum(weightWeak, weightWeak, weightWeak,
		weightWeak*churnDormant, weightWeak*churnDormant, weightWeak*churnDormant,
		weightWeak*churnDormant, weightWeak*churnDormant)
	if !scoreAtLeast(three, 3) {
		t.Fatalf("exact 3.0 accumulated as %v does not reach 3", three)
	}
	if got := (scored{score: three}).passWeight(journal.ReviewHistory{}, true); got != 2 {
		t.Fatalf("exact 3.0 got %d passes, want 2", got)
	}
	eight := sum(weightWeak, weightWeak, weightWeak, weightWeak*churnDormant,
		weightStrong*churnBonus, weightNormal*churnDormant, weightNormal*churnDormant,
		weightStrong*churnBonus)
	if !scoreAtLeast(eight, 8) {
		t.Fatalf("exact 8.0 accumulated as %v does not reach 8", eight)
	}
	if got := (scored{score: eight}).passWeight(journal.ReviewHistory{}, true); got != 3 {
		t.Fatalf("exact 8.0 got %d passes, want 3", got)
	}
	if scoreAtLeast(2.999, 3) || scoreAtLeast(0.499, minScore) || scoreAtLeast(7.999, 8) {
		t.Fatal("a score a thousandth below a cutoff reached it")
	}

}

// TestCookedHistoriesLandOnExactThousandths pins the two cooked
// histories through the shipped gates, in scoreUnits:
// 0.5 x3 + 0.3 x5 is 2.9999999999999996 as float64 and must tie a clean
// 3.0 (passWeight 2, not 1); 0.5 x3 + 0.3 + 2.5 + 0.6 + 0.6 + 2.5 is
// 7.999999999999999 and must reach 8 (passWeight 3). The products are
// written as the rule table writes them (weight x strength), so a
// float reassociation on either side (a rewrite in Review, a
// reorder in sortScored) moves a lane off its thousandths and fails
// here where the exact-decimal sums are stated.
func TestCookedHistoriesLandOnExactThousandths(t *testing.T) {
	sum := func(terms ...float64) float64 {
		s := 0.0
		for _, v := range terms {
			s += v
		}
		return s
	}
	cooking := []struct {
		name  string
		score float64
		units int64
	}{
		{"exact three", sum(weightWeak, weightWeak, weightWeak,
			weightWeak*churnDormant, weightWeak*churnDormant, weightWeak*churnDormant,
			weightWeak*churnDormant, weightWeak*churnDormant), 3000},
		{"exact eight", sum(weightWeak, weightWeak, weightWeak, weightWeak*churnDormant,
			weightStrong*churnBonus, weightNormal*churnDormant, weightNormal*churnDormant,
			weightStrong*churnBonus), 8000},
	}
	for _, c := range cooking {
		if got := scoreUnits(c.score); got != c.units {
			t.Errorf("%s: scoreUnits(%v) = %d, want %d", c.name, c.score, got, c.units)
		}
	}
	if got := (scored{score: cooking[0].score}).passWeight(journal.ReviewHistory{}, true); got != 2 {
		t.Errorf("exact three passWeight = %d, want 2", got)
	}
	if got := (scored{score: cooking[1].score}).passWeight(journal.ReviewHistory{}, true); got != 3 {
		t.Errorf("exact eight passWeight = %d, want 3", got)
	}
}

// Extension-table test for the exported IsSource the split dealers
// rely on (runner/split.go): a copy
// handed only LICENSE and a lockfile spends a whole run on nothing.
func TestIsSourcePinsTheExtensionTableDirect(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"main.go", true}, {"src/app/main.PY", true}, {"a/b/c.rs", true},
		{"script.SH", true}, {"dir.d/main", false}, {"noext", false},
		{"trailing.", false}, {".go", true}, {"README.md", false},
		{"LICENSE", false}, {"go.mod", false}, {"archive.tar.gz", false},
		{"", false}, {"a/b/", false}, {"x/.hidden.py", true}, {"UPPER.GO", true},
	}
	for _, c := range cases {
		if got := IsSource(c.path); got != c.want {
			t.Errorf("IsSource(%q) = %v, want %v", c.path, got, c.want)
		}
	}
	if len(sourceExts) == 0 {
		t.Fatal("sourceExts is empty; the loop below would assert nothing")
	}
	for ext := range sourceExts {
		if !IsSource("file" + ext) {
			t.Errorf("IsSource(%q) = false, want true for a table extension", "file"+ext)
		}
		if !IsSource("FILE" + strings.ToUpper(ext)) {
			t.Errorf("IsSource folded = false for %q, want true", ext)
		}
	}
}

// TestScoreUnitsRoundHalfAwayFromZero pins the thousandth rounding: a
// score on the half-thousandth boundary rounds away from zero, and one
// below it rounds toward zero, on both signs. Truncation or banker's
// rounding would move a boundary score across a cutoff.
func TestScoreUnitsRoundHalfAwayFromZero(t *testing.T) {
	cases := []struct {
		score float64
		want  int64
	}{
		{2.9995, 3000},
		{3.0004, 3000},
		{2.9994, 2999},
		{0.0005, 1},
		{-0.0005, -1},
		{-2.9995, -3000},
		{-2.9994, -2999},
	}
	for _, c := range cases {
		if got := scoreUnits(c.score); got != c.want {
			t.Errorf("scoreUnits(%v) = %d, want %d", c.score, got, c.want)
		}
	}
	if !scoreAtLeast(2.9995, 3) || scoreAtLeast(2.9994, 3) {
		t.Fatal("half-thousandth rounding does not straddle the 3 cutoff")
	}
}

// TestScoreUnitsSaturate pins the cast at the edges int64(score*1000+0.5)
// wrapped: a huge or infinite score converted to MinInt64 and sorted below
// every real score, and a negative half rounded toward zero instead of
// away. Scores in range are unchanged (see the boundary test above); NaN
// must reach no cutoff.
func TestScoreUnitsSaturate(t *testing.T) {
	if got := scoreUnits(math.Inf(1)); got != math.MaxInt64 {
		t.Fatalf("scoreUnits(+Inf) = %d, want MaxInt64", got)
	}
	if got := scoreUnits(math.Inf(-1)); got != math.MinInt64 {
		t.Fatalf("scoreUnits(-Inf) = %d, want MinInt64", got)
	}
	if got := scoreUnits(1e18); got != math.MaxInt64 {
		t.Fatalf("scoreUnits(1e18) = %d, want MaxInt64", got)
	}
	if got := scoreUnits(-0.0005); got != -1 {
		t.Fatalf("scoreUnits(-0.0005) = %d, want -1 (round half away from zero)", got)
	}
	if scoreAtLeast(math.NaN(), minScore) {
		t.Fatal("NaN score reached the minScore cutoff")
	}
	if !scoreAtLeast(math.Inf(1), 8) || scoreAtLeast(math.Inf(-1), minScore) {
		t.Fatal("infinite scores do not saturate to the cutoff extremes")
	}
}

func BenchmarkCompileMarks(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if t := compileMarks(marks); len(t.ends) < len(marks) {
			b.Fatal("the table lost needles")
		}
	}
}

// The heads are lowercase, so the figure compares with that of a scan that is
// handed folded text; this one folds as it reads.
func BenchmarkMarkFoundBucketed(b *testing.B) {
	// Representative Go/JS-like head (~8 KiB) with common identifiers and no
	// early saturation, plus a dense hit head and a non-matching filler head.
	goHead := bytes.Repeat([]byte("package main\nfunc handle(w http.ResponseWriter, r *http.Request) { _ = r.URL.Path }\n"), 100)
	if len(goHead) > peekBytes {
		goHead = goHead[:peekBytes]
	}
	goHead = asciiFold(nil, goHead)

	missHead := bytes.Repeat([]byte("0123456789abcdefghijklmnopqrstuvwxyz \n"), 220)
	if len(missHead) > peekBytes {
		missHead = missHead[:peekBytes]
	}
	missHead = asciiFold(nil, missHead)

	denseHead := bytes.Repeat([]byte("fetch(x) redis sql grpc mutex atomic _mm256_add_ps vkcreateinstance pytest_benchmark "), 100)
	if len(denseHead) > peekBytes {
		denseHead = denseHead[:peekBytes]
	}
	denseHead = asciiFold(nil, denseHead)

	cases := []struct {
		name string
		head []byte
	}{
		{"go_head_8k", goHead},
		{"miss_head_8k", missHead},
		{"dense_head_8k", denseHead},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			s := signals{mark: make(map[string]int, 16)}
			b.ResetTimer()
			for b.Loop() {
				clear(s.mark)
				s.settled = kindSet{}
				builtinMarks().scan(&s, tc.head, kindSet{})
			}
		})
	}
}

func TestFastSuggestPowerReview(t *testing.T) {
	has := func(t *testing.T, files []string) bool {
		t.Helper()
		root := tree(t, files...)
		for _, p := range reviews(t, root, []string{"power-review", "code-review"}, prompt.Set{}) {
			if p.Name == "power-review" {
				return true
			}
		}
		return false
	}
	if !has(t, []string{"src/wake.c\x00#include <windows.h>\nvoid keep(void) { SetThreadExecutionState(ES_SYSTEM_REQUIRED); }\n"}) {
		t.Error("explicit power API should suggest power-review")
	}
	if !has(t, []string{"daemon/main.go\x00package main\nimport \"time\"\nfunc main() { go func() { t := time.NewTicker(time.Second); _ = t }() }\n"}) {
		t.Error("periodic ticker in concurrent program should suggest power-review")
	}
	if has(t, []string{"lib/math.go\x00package math\nfunc Add(a, b int) int { return a + b }\n"}) {
		t.Error("plain library should not suggest power-review")
	}
	if has(t, []string{
		"src/lib.go\x00package lib\nfunc Run() {}\n",
		"tests/wake_test.go\x00package lib\nimport \"time\"\nfunc TestTick() { _ = time.NewTicker(time.Second); go func(){}() }\n",
	}) {
		t.Error("timers only in tests should not suggest power-review")
	}
}
