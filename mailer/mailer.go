package mailer

import (
	"crypto/tls"
	"net/mail"
	"net/smtp"
	"os"

	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/mailer/mails"
	"ruehrstaat-backend/util"
)

var log = logging.Logger{Package: "mailer"}

func SendMail(receiver string, mail mails.Mail, locale string) {
	err := sendMail(receiver, mail, locale)

	if err != nil {
		log.Println("Failed to send:", err)
		panic(err)
	}
}

func SendMailGraceful(receiver string, mail mails.Mail, locale string) *errors.RstError {
	err := sendMail(receiver, mail, locale)

	if err != nil {
		return ErrFailedToSendEmail
	}
	return nil
}

func SendBulkMail(receivers []string, mail mails.Mail, locale string) {
	errors := make([]errors.RstError, 0)

	for _, receiver := range receivers {
		err := sendMail(receiver, mail, locale)

		if err != nil {
			errors = append(errors, *err)
		}
	}

	if len(errors) > 0 {
		panic(errors)
	}
}

func sendMail(toAddr string, mailTemplate mails.Mail, locale string) *errors.RstError {
	if os.Getenv("SMTP_DISABLED") == "true" {
		return nil
	}

	from, err := mail.ParseAddress(os.Getenv("SMTP_FROM"))

	if err != nil {
		log.Println("Failed to parse from address")
		return errors.NewFromError(err)
	}

	to := mail.Address{Address: toAddr, Name: ""}

	fromLine := "From: " + from.String() + "\n"
	toLine := "To: " + to.String() + "\n"
	subject := "Subject: " + mailTemplate.GetSubject(locale) + "!\n"
	mime := "MIME-version: 1.0;\nContent-Type: text/html; charset=\"UTF-8\";\n\n"
	body := buildTemplate(mailTemplate.GetName(), mailTemplate.GetBody(locale), locale)
	msg := []byte(fromLine + toLine + subject + mime + body)

	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")

	measure := util.MeasureTime("SEND_MAIL")

	auth := smtp.PlainAuth("", os.Getenv("SMTP_USER"), os.Getenv("SMTP_PASS"), host)

	tlsconfig := &tls.Config{ServerName: host}

	measure.BeginBreakpoint("Dial")
	client, err := smtp.Dial(host + ":" + port)
	if err != nil {
		return errors.NewFromError(err)
	}
	defer client.Close()
	measure.EndBreakpoint("Dial")

	// No plaintext fallback: credentials and mail content only travel over verified TLS.
	measure.BeginBreakpoint("StartTLS")
	if err = client.StartTLS(tlsconfig); err != nil {
		return errors.NewFromError(err)
	}
	measure.EndBreakpoint("StartTLS")

	measure.BeginBreakpoint("Sending")
	if err = client.Auth(auth); err != nil {
		return errors.NewFromError(err)
	}
	if err = client.Mail(from.Address); err != nil {
		return errors.NewFromError(err)
	}

	if err = client.Rcpt(to.Address); err != nil {
		return errors.NewFromError(err)
	}

	w, err := client.Data()

	if err != nil {
		return errors.NewFromError(err)
	}

	_, err = w.Write(msg)

	if err != nil {
		return errors.NewFromError(err)
	}

	err = w.Close()

	if err != nil {
		return errors.NewFromError(err)
	}

	err = client.Quit()

	if err != nil {
		return errors.NewFromError(err)
	}

	measure.EndBreakpoint("Sending")
	measure.End()

	return nil
}
