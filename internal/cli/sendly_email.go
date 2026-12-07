package cli

import (
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/sendly"
)

type sendlyProject struct{ Value, Source string }

func resolveSendlyProject(cmd *cobra.Command, p config.Resolved, payloadProject string) (sendlyProject, error) {
	flag := cmd.Flags().Lookup("project")
	if flag != nil && cmd.Flags().Changed("project") {
		value := flag.Value.String()
		if !sendly.ValidID(value) {
			return sendlyProject{}, output.Fail(1, "validation", "A project UUID is required.", "Use --project <uuid> or configure a valid default_project.")
		}
		if payloadProject != "" && !strings.EqualFold(value, payloadProject) {
			return sendlyProject{}, output.Fail(1, "validation", "The JSON project_id conflicts with --project.", "Use the same project in both places or omit project_id from the file.")
		}
		return sendlyProject{Value: strings.ToLower(value), Source: "flag"}, nil
	}
	if payloadProject != "" {
		return sendlyProject{Value: strings.ToLower(payloadProject), Source: "input"}, nil
	}
	if p.DefaultProject != "" {
		if !sendly.ValidID(p.DefaultProject) {
			return sendlyProject{}, output.Fail(1, "validation", "The configured default_project is not a UUID.", "Set a valid project UUID or pass --project.")
		}
		return sendlyProject{Value: strings.ToLower(p.DefaultProject), Source: p.Sources["default_project"]}, nil
	}
	return sendlyProject{}, output.Fail(1, "validation", "Sendly email operations require a project UUID.", "Pass --project <uuid>, include project_id in the send file, or configure default_project.")
}

func projectMeta(project sendlyProject) map[string]any {
	return map[string]any{"project": project.Value, "source": project.Source}
}

func (a *app) sendlyEmailCommands() *cobra.Command {
	root := group("emails", "Send one project-scoped email and inspect its stored record/events")
	root.AddCommand(a.sendlyEmailSendCommand(), a.sendlyEmailListCommand(), a.sendlyEmailShowCommand())
	return root
}

func (a *app) sendlyEmailSendCommand() *cobra.Command {
	var files []string
	var projectFlag string
	c := command("send", "Send one email to one recipient", "project", "sends exactly one email; no automatic retry", "tessera sendly emails send --project <project-uuid> --file email.json --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		if len(files) != 1 || files[0] == "" {
			return output.Fail(1, "validation", "Exactly one Sendly email JSON file/stdin source is required.", "Use --file <path> or --file -.")
		}
		raw, err := a.readInput(files[0])
		if err != nil {
			return err
		}
		in, err := sendly.DecodeEmailInput(raw)
		if err != nil {
			return err
		}
		inputProject := ""
		if rawID, ok := in["project_id"]; ok {
			_ = json.Unmarshal(rawID, &inputProject)
		}
		p, err := a.resolveService("sendly")
		if err != nil {
			return err
		}
		project, err := resolveSendlyProject(cmd, p, inputProject)
		if err != nil {
			return err
		}
		client, p, err := a.sendlyClient(cmd.Context())
		if err != nil {
			return err
		}
		result, err := client.SendEmail(cmd.Context(), in, project.Value)
		if err != nil {
			e := *output.AsError(err)
			meta := map[string]any{"profile": p.Name, "service": "sendly", "scope": projectMeta(project)}
			if old, ok := e.Meta.(map[string]any); ok {
				for k, v := range old {
					meta[k] = v
				}
			}
			e.Meta = meta
			return &e
		}
		if result.Failed {
			e := output.Fail(8, "operation_failed", "Sendly recorded this email as failed.", "Review error_message and the stored events; do not resend without checking whether the recipient received it.")
			e.Meta = map[string]any{"schema_version": output.SchemaVersion, "service": "sendly", "profile": p.Name, "scope": projectMeta(project), "result": result.Record, "email_id": emailID(result.Record), "status": "failed", "delivery_confirmed": false, "mutation_attempted": true, "retried": false, "reconciliation_command": []string{"tessera", "sendly", "emails", "show", emailID(result.Record), "--project", project.Value, "--agent"}}
			return e
		}
		return a.success(result.Record, "sendly", p.Name, "project", map[string]any{"scope": projectMeta(project), "delivery_confirmed": false, "status": emailStatus(result.Record), "email_id": emailID(result.Record), "mutation_attempted": true, "retried": false})
	})
	c.Flags().StringArrayVar(&files, "file", nil, "Exactly one JSON file or - for stdin; repeated sources are rejected")
	_ = c.MarkFlagRequired("file")
	c.Flags().StringVar(&projectFlag, "project", "", "Project UUID (or use JSON project_id / configured default_project)")
	c.Annotations["input_format"] = "one JSON object: to (one email address), and either template_id/template_alias or inline from_email, subject, html; optional project_id, reply_to, text, template_variables, tags, metadata, idempotency_key; cc/bcc must be empty"
	c.Long = "The service receives one POST /emails request with an explicit project_id. Exactly one recipient is supported; nonempty cc/bcc, multiple recipients, and template/inline conflicts are rejected before sending. HTTP 200 with status=failed exits 8 and retains the email record. sent/queued means the provider accepted or queued it; it does not prove delivery. Timeout is uncertain; inspect the project's email list before sending again. idempotency_key does not enable automatic retry or guarantee deduplication. Use only a designated test recipient for live acceptance."
	return c
}

func emailID(raw json.RawMessage) string {
	var v struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.ID
}
func emailStatus(raw json.RawMessage) string {
	var v struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.Status
}

func (a *app) sendlyEmailListCommand() *cobra.Command {
	o := pagination.Options{}
	var projectFlag, status, toEmail, subject, query, tag string
	c := command("list", "List emails within one project", "project", "read-only", "tessera sendly emails list --project <project-uuid> --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		if err := o.Validate(); err != nil {
			return err
		}
		p, err := a.resolveService("sendly")
		if err != nil {
			return err
		}
		project, err := resolveSendlyProject(cmd, p, "")
		if err != nil {
			return err
		}
		client, p, err := a.sendlyClient(cmd.Context())
		if err != nil {
			return err
		}
		data, meta, err := client.Emails(cmd.Context(), sendly.EmailListOptions{Pagination: o, ProjectID: project.Value, Status: status, ToEmail: toEmail, Subject: subject, Query: query, Tag: tag})
		if err != nil {
			return err
		}
		return a.success(filter(data, a.fields), "sendly", p.Name, "project", map[string]any{"scope": projectMeta(project), "pagination": meta})
	})
	c.Flags().StringVar(&projectFlag, "project", "", "Project UUID (or configured default_project)")
	c.Flags().IntVar(&o.Page, "page", 1, "First page (>= 1)")
	c.Flags().IntVar(&o.Size, "size", 50, "Page size (1..100)")
	c.Flags().BoolVar(&o.All, "all", false, "Fetch bounded pages")
	c.Flags().IntVar(&o.MaxItems, "max-items", 1000, "Maximum items for --all")
	c.Flags().StringVar(&status, "status", "", "Exact email status")
	c.Flags().StringVar(&toEmail, "to-email", "", "Case-insensitive recipient substring")
	c.Flags().StringVar(&subject, "subject", "", "Case-insensitive subject substring")
	c.Flags().StringVar(&query, "query", "", "Search recipient or subject")
	c.Flags().StringVar(&tag, "tag", "", "Exact tag membership")
	c.Annotations["fields"] = "id,project_id,to_email,subject,status,provider,provider_message_id,error_message,tags,metadata,sent_at,created_at,updated_at"
	c.Long = "Always sends the resolved project_id in the list query. Pagination metadata is preserved. The backend filters by the requested project; each returned record is also checked against it."
	return c
}

func (a *app) sendlyEmailShowCommand() *cobra.Command {
	var projectFlag string
	c := command("show <uuid>", "Show one project email and its stored delivery events", "project", "read-only", "tessera sendly emails show <email-uuid> --project <project-uuid> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if !sendly.ValidID(args[0]) {
			return badSendlyID()
		}
		p, err := a.resolveService("sendly")
		if err != nil {
			return err
		}
		project, err := resolveSendlyProject(cmd, p, "")
		if err != nil {
			return err
		}
		client, p, err := a.sendlyClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Email(cmd.Context(), args[0], project.Value)
		if err != nil {
			return err
		}
		return a.success(filter(data, a.fields), "sendly", p.Name, "project", map[string]any{"scope": projectMeta(project)})
	})
	c.Flags().StringVar(&projectFlag, "project", "", "Project UUID (or configured default_project)")
	c.Annotations["fields"] = "id,project_id,to_email,subject,status,provider,provider_message_id,error_message,events,tags,metadata,sent_at,created_at,updated_at"
	c.Long = "Passes project_id for service authorization, then checks the returned email's actual project_id before reporting success. Includes the service's stored delivery events; sent does not mean delivered."
	return c
}
