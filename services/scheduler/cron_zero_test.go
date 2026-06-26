package main

import (
	"testing"
	"time"

	"github.com/robfig/cron/v3"
)

// scheduler IMPORTANT 회귀 가드 — 불가능 cron 표현이 zero-value 로 garbage 발화하지 않는다.
//
// robfig/cron 의 Next 는 도래 불가능한 표현("0 0 30 2 *" = 2월 30일)에 5년 탐색 후 zero-value 를 반환한다.
// zero(서기 1년)는 !zero.After(now)=true 라, rrule 경로의 !occ.IsZero() 같은 가드가 없으면 1회 garbage
// 발화된다(이후 firedCache 마킹으로 침묵). decideCron 의 IsZero 가드가 이를 막아야 한다.
// 수정 전(가드 제거)엔 fire=true 로 실패, 수정 후엔 fire=false 로 통과.
func TestDecideCronImpossibleSpecNoFire(t *testing.T) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	loc, _ := time.LoadLocation("Asia/Seoul")
	now := time.Date(2026, 6, 27, 12, 0, 0, 0, loc)
	lastScan := now.Add(-10 * time.Second)

	sched, err := parser.Parse("0 0 30 2 *") // 2월 30일 — 절대 도래 안 함
	if err != nil {
		t.Fatalf("parse(불가능 표현): %v", err)
	}
	// 전제 확인: 라이브러리가 실제로 zero 를 반환하는가(반환 안 하면 가드 전제 자체가 바뀐 것).
	if !sched.Next(lastScan).IsZero() {
		t.Skip("robfig/cron 이 더 이상 zero 반환 안 함 — 가드 전제 변경, 테스트 재검토 필요")
	}

	if occ, fire := decideCron(sched, lastScan, now); fire {
		t.Fatalf("불가능 cron 이 발화로 판정됨(zero-value garbage 발화): occ=%v", occ)
	}
}

// 정상 cron 은 창 내에서 정상 발화 판정되어야 한다(가드가 과잉 차단하지 않음을 보증).
func TestDecideCronNormalFires(t *testing.T) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	loc, _ := time.LoadLocation("Asia/Seoul")
	now := time.Date(2026, 6, 27, 12, 0, 30, 0, loc)
	lastScan := now.Add(-10 * time.Second) // 12:00:20 → 창 (12:00:20, 12:00:30]

	sched, _ := parser.Parse("* * * * *") // 매분 0초
	// 다음 발화 = 12:01:00 은 창 밖 → 미발화가 정상(창 (lastScan, now] 경계 확인).
	if _, fire := decideCron(sched, lastScan, now); fire {
		t.Fatal("창 밖 occurrence 가 발화 판정됨")
	}

	// 창이 분 경계를 포함하면 발화.
	now2 := time.Date(2026, 6, 27, 12, 1, 5, 0, loc)
	lastScan2 := now2.Add(-10 * time.Second) // 12:00:55 → 창에 12:01:00 포함
	if _, fire := decideCron(sched, lastScan2, now2); !fire {
		t.Fatal("창 내 정상 cron occurrence 가 미발화 판정")
	}
}
