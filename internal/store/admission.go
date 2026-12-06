package store

import "context"

type AdmissionTicket struct {
	Registration, ExamID, Title, Student, Number, Region, Venue, Room string
	Starts, Ends                                                      int64
}

func (s *Store) AdmissionTicket(ctx context.Context, owner int64, registration string) (AdmissionTicket, error) {
	var ticket AdmissionTicket
	err := s.QueryRowContext(ctx, `SELECT r.id,e.id,e.title,u.name,u.student_no,e.region,e.venue,e.room,e.starts_at,e.ends_at
		FROM registrations r JOIN exams e ON e.id=r.exam_id JOIN users u ON u.id=r.student_id
		WHERE r.id=? AND r.student_id=? AND r.state='confirmed'
		AND EXISTS (SELECT 1 FROM orders o WHERE o.registration_id=r.id AND o.state='paid')`,
		registration, owner).Scan(&ticket.Registration, &ticket.ExamID, &ticket.Title, &ticket.Student,
		&ticket.Number, &ticket.Region, &ticket.Venue, &ticket.Room, &ticket.Starts, &ticket.Ends)
	return ticket, err
}
