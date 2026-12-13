package inventory

import (
	"context"
	"errors"
	"fmt"
)

func SampleDormitoryIDs() []string {
	return []string{"dev-test-dorm-1", "dev-test-dorm-2", "dev-test-dorm-3"}
}

type SampleSummary struct{ Dormitories, Rooms, Beds int }

// SeedSampleFund adds a repeatable testing hierarchy through the same audited
// services as the UI. Existing objects and their statuses are never reset.
// The development-only caller must first assign the three root IDs to the writer.
func (s *Service) SeedSampleFund(ctx context.Context, writer string) (SampleSummary, error) {
	result := SampleSummary{}
	ensure := func(parent Location, kind Kind, draft Draft) (Node, error) {
		detail, err := s.Detail(ctx, writer, parent)
		if err != nil {
			return Node{}, err
		}
		for _, node := range append(detail.Ancestors, detail.Node) {
			if node.Archived {
				return Node{}, ErrArchived
			}
		}
		for _, child := range detail.Children {
			if (child.Name == draft.Name && kind == Building) || (child.Number == draft.Number && kind != Building) {
				if child.Archived {
					return Node{}, ErrArchived
				}
				return child, nil
			}
		}
		return s.Save(ctx, writer, parent, kind, draft, true, 0)
	}
	names := []string{"Тест: Алатау / Үлгі: Алатау", "Тест: Сарыарка / Үлгі: Сарыарқа", "Тест: Жетісу / Үлгі: Жетісу"}
	for i, id := range SampleDormitoryIDs() {
		p := Location{DormitoryID: id}
		_, err := s.Detail(ctx, writer, p)
		if errors.Is(err, ErrNotFound) {
			_, err = s.Save(ctx, writer, p, Dormitory, Draft{Name: names[i], Address: fmt.Sprintf("Тестовый кампус, корпус %d / Үлгі кампусы", i+1), Operator: "Тестовый университет", UseBasis: "ТЕСТОВЫЕ ДАННЫЕ — не реальные сведения", Contacts: "testing@example.invalid", Description: "Демонстрационный объект для проверки заявлений и бронирования. Үлгі деректері.", Published: true}, true, 0)
		}
		if err != nil {
			return result, err
		}
		result.Dormitories++
		b, err := ensure(p, Building, Draft{Name: "Корпус А / А корпусы"})
		if err != nil {
			return result, err
		}
		p.BuildingID = b.ID
		for floor := 1; floor <= 2; floor++ {
			f, err := ensure(p, Floor, Draft{Number: fmt.Sprint(floor)})
			if err != nil {
				return result, err
			}
			fp := p
			fp.FloorID = f.ID
			for room := 1; room <= 2; room++ {
				r, err := ensure(fp, Room, Draft{Number: fmt.Sprintf("%d%02d", floor, room), Capacity: "3", Area: "24", Equipment: "Три кровати, столы, шкафы / Үш төсек, үстелдер, шкафтар", Sanitary: "Душ и кухня на этаже / Қабаттағы душ пен асүй", Accessible: floor == 1, AccessibilityNotes: "Тестовые характеристики / Үлгі сипаттамалары", PriceMinor: "2500000", Currency: "KZT", PricePeriod: "месяц"})
				if err != nil {
					return result, err
				}
				result.Rooms++
				rp := fp
				rp.RoomID = r.ID
				for bed := 1; bed <= 3; bed++ {
					if _, err := ensure(rp, Bed, Draft{Number: fmt.Sprint(bed), Basis: "ТЕСТ: первоначальное создание койко-места"}); err != nil {
						return result, err
					}
					result.Beds++
				}
			}
		}
	}
	return result, nil
}
