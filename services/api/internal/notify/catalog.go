package notify

import "sort"

var templates = []Template{
	{
		Key: "account.welcome", Category: CategoryAccount, Accent: AccentOK, Security: true,
		Subject: "Seu acesso ao Hermes está pronto",
		Eyebrow: "Primeiro acesso", Title: "Bem-vindo ao **Hermes**, {{.first_name}}.",
		Lead: "Sua conta foi criada por {{.actor}} e já pode ser usada. O Hermes é a central onde as movimentações financeiras dos clientes são conciliadas, auditadas contra contrato e transformadas em evidência.",
		Body: []string{
			"No primeiro acesso a plataforma pede a troca da senha e, se o seu papel exigir, conduz a matrícula do segundo fator. Guarde os códigos de recuperação fora da plataforma.",
			"O que você enxerga e o que pode decidir vem do papel atribuído à sua conta. Enquanto nenhum papel for concedido, o acesso fica limitado à tela inicial.",
		},
		ActionLabel: "Entrar no Hermes",
		Note:        "Ninguém do Hermes vai pedir sua senha ou um código de verificação por e-mail, telefone ou mensagem. Se receber um pedido desses, ele não é nosso.",
		Vars:        []string{"first_name", "actor"},
	},
	{
		Key: "account.password_changed", Category: CategoryAccount, Accent: AccentWarn, Security: true,
		Subject: "A senha da sua conta foi alterada",
		Eyebrow: "Segurança da conta", Title: "A senha da sua conta **mudou**.",
		Lead:        "A alteração foi registrada agora e vale para os próximos acessos. As demais sessões abertas foram encerradas.",
		ActionLabel: "Rever minhas sessões",
		Note:        "Se não foi você quem trocou, entre em contato imediatamente com quem administra a instância: a conta pode estar comprometida.",
	},
	{
		Key: "account.mfa_enrolled", Category: CategoryAccount, Accent: AccentOK, Security: true,
		Subject: "Segundo fator ativado na sua conta",
		Eyebrow: "Segurança da conta", Title: "Segundo fator **ativado**.",
		Lead: "A partir de agora, entrar na sua conta exige também o código do aplicativo autenticador.",
		Body: []string{"Os códigos de recuperação entregues na matrícula são de uso único. Guarde-os fora da plataforma e fora do mesmo dispositivo que gera os códigos."},
		Note: "Se não foi você, a conta pode estar comprometida: fale com quem administra a instância.",
	},
	{
		Key: "account.mfa_disabled", Category: CategoryAccount, Accent: AccentHot, Security: true,
		Subject: "Segundo fator desativado na sua conta",
		Eyebrow: "Segurança da conta", Title: "Segundo fator **desativado**.",
		Lead:        "A proteção de dois fatores da sua conta foi removida. Entrar passa a exigir apenas a senha.",
		ActionLabel: "Reativar o segundo fator",
		Note:        "Papéis com poder de autorizar contestação não operam sem segundo fator. Se a desativação não foi sua, trate como incidente.",
	},
	{
		Key: "account.recovery_code_used", Category: CategoryAccount, Accent: AccentWarn, Security: true,
		Subject: "Um código de recuperação foi usado",
		Eyebrow: "Segurança da conta", Title: "Um código de recuperação **foi usado**.",
		Lead: "Esse código era de uso único e já não vale mais. Restam {{.remaining}}.",
		Body: []string{"Se você perdeu o aplicativo autenticador, matricule outro agora e gere novos códigos. Códigos de recuperação acabam, e sem eles a recuperação passa a depender de quem administra a instância."},
		Vars: []string{"remaining"},
	},
	{
		Key: "account.new_session", Category: CategoryAccount, Accent: AccentCold, Security: true,
		Subject: "Novo acesso à sua conta no Hermes",
		Eyebrow: "Segurança da conta", Title: "Novo acesso à **sua conta**.",
		Lead:        "Registramos um acesso a partir de um dispositivo que ainda não tinha entrado nesta conta.",
		ActionLabel: "Rever minhas sessões",
		Note:        "Reconhece o acesso? Não precisa fazer nada. Não reconhece? Encerre a sessão, troque a senha e avise quem administra a instância.",
	},
	{
		Key: "account.role_changed", Category: CategoryAccount, Accent: AccentCold, Security: true,
		Subject: "Suas permissões no Hermes mudaram",
		Eyebrow: "Permissões", Title: "Suas permissões **mudaram**.",
		Lead:        "{{.actor}} alterou o que a sua conta pode ver e decidir na plataforma.",
		ActionLabel: "Ver a plataforma",
		Vars:        []string{"actor"},
	},

	{
		Key: "ingestion.completed", Category: CategoryOps, Accent: AccentOK,
		Subject: "Importação concluída: {{.file_name}}",
		Eyebrow: "Importação", Title: "**{{.file_name}}** foi importado.",
		Lead:        "As linhas válidas foram promovidas ao núcleo financeiro em uma única transação. O arquivo original continua guardado como prova de origem.",
		ActionLabel: "Abrir a importação",
		Vars:        []string{"file_name"},
	},
	{
		Key: "ingestion.failed", Category: CategoryOps, Accent: AccentHot,
		Subject: "A importação de {{.file_name}} não concluiu",
		Eyebrow: "Importação", Title: "**{{.file_name}}** não foi importado.",
		Lead:        "Nada entrou na base financeira. O motivo está registrado na importação e o arquivo pode ser reprocessado depois da correção.",
		ActionLabel: "Ver o que falhou",
		Vars:        []string{"file_name"},
	},
	{
		Key: "reconciliation.critical", Category: CategoryOps, Accent: AccentHot,
		Subject: "Inconsistência crítica na conciliação de {{.client}}",
		Eyebrow: "Conciliação", Title: "Inconsistência **crítica** encontrada.",
		Lead:        "A divergência afeta saldo bancário já conciliado ou rompe a identidade contábil por valor acima do limite material da instância.",
		Body:        []string{"Isto não é uma diferença trivial: enquanto não for decidida, qualquer relatório do período herda a dúvida."},
		ActionLabel: "Abrir a conciliação",
		Vars:        []string{"client"},
	},
	{
		Key: "integration.sync_failed", Category: CategoryOps, Accent: AccentWarn,
		Subject: "A integração {{.provider}} parou de sincronizar",
		Eyebrow: "Integrações", Title: "**{{.provider}}** parou de sincronizar.",
		Lead:        "A última tentativa falhou e os dados dessa fonte estão desatualizados desde então. Nenhum dado foi inventado para cobrir o intervalo.",
		ActionLabel: "Ver a integração",
		Vars:        []string{"provider"},
	},
	{
		Key: "integration.sync_review", Category: CategoryOps, Accent: AccentWarn,
		Subject: "Registros para revisar na sincronização de {{.provider}}",
		Eyebrow: "Integrações", Title: "**{{.provider}}** trouxe registros para revisar.",
		Lead:        "A sincronização concluiu, mas parte dos registros ficou em conflito ou foi rejeitada. Nada foi alterado no financeiro para esses registros.",
		ActionLabel: "Revisar os registros",
		Vars:        []string{"provider"},
	},
	{
		Key: "integration.credential_expiring", Category: CategoryOps, Accent: AccentWarn,
		Subject: "A credencial de {{.provider}} vence em {{.days}} dias",
		Eyebrow: "Integrações", Title: "A credencial de **{{.provider}}** está para vencer.",
		Lead:        "Quando vencer, a sincronização para e a fonte passa a depender de envio de arquivo.",
		ActionLabel: "Renovar a credencial",
		Vars:        []string{"provider", "days"},
	},
	{
		Key: "task.dead_letter", Category: CategoryOps, Accent: AccentHot,
		Subject: "Uma tarefa desistiu depois de todas as tentativas",
		Eyebrow: "Operação", Title: "Uma tarefa foi para **dead_letter**.",
		Lead:        "O processamento tentou o limite de vezes e parou. O que dependia dessa tarefa não aconteceu.",
		ActionLabel: "Abrir as tarefas",
	},

	{
		Key: "audit.completed", Category: CategoryReview, Accent: AccentOK,
		Subject: "Auditoria concluída: {{.audit}}",
		Eyebrow: "Auditoria", Title: "A auditoria **{{.audit}}** terminou.",
		Lead:        "Os verificadores rodaram e os achados estão prontos para classificação. Nenhum achado é conclusivo antes da revisão humana.",
		ActionLabel: "Revisar os achados",
		Vars:        []string{"audit"},
	},
	{
		Key: "leakage.detected", Category: CategoryReview, Accent: AccentWarn,
		Subject: "Vazamento de receita detectado em {{.client}}",
		Eyebrow: "Vazamento de receita", Title: "Possível **vazamento de receita**.",
		Lead:        "Os detectores encontraram perdas que ainda não estavam registradas como perda. Os valores entram como identificados ou estimados, nunca como recuperados.",
		ActionLabel: "Ver os achados",
		Note:        "Valor estimado não é valor recuperado, e os dois nunca são somados. A promoção de estágio exige justificativa registrada.",
		Vars:        []string{"client"},
	},
	{
		Key: "report.ready", Category: CategoryReview, Accent: AccentOK,
		Subject: "Seu relatório está pronto",
		Eyebrow: "Relatórios", Title: "Relatório **pronto** para download.",
		Lead:        "O arquivo traz período, filtros, fontes, metodologia, responsável e as limitações conhecidas da análise.",
		ActionLabel: "Baixar o relatório",
		Note:        "O link do arquivo é assinado e de validade curta, e cada download fica registrado na trilha de atividade.",
	},
	{
		Key: "contract.clause_changed", Category: CategoryReview, Accent: AccentWarn,
		Subject: "Cláusula alterada em {{.contract}}",
		Eyebrow: "Contratos", Title: "Uma cláusula de **{{.contract}}** mudou.",
		Lead:        "A versão anterior continua no histórico. Auditorias que usaram a cláusula antiga mantêm a versão que aplicaram.",
		ActionLabel: "Ver o contrato",
		Vars:        []string{"contract"},
	},
	{
		Key: "tax.rule_changed", Category: CategoryReview, Accent: AccentWarn,
		Subject: "Uma regra tributária foi alterada",
		Eyebrow: "Inteligência tributária", Title: "Regra tributária **alterada**.",
		Lead:        "Cálculos continuam usando a regra vigente na data do fato gerador, não a mais recente. A alteração está versionada.",
		ActionLabel: "Ver a regra",
	},

	{
		Key: "dispute.authorized", Category: CategoryDispute, Accent: AccentOK,
		Subject: "Contestação autorizada: {{.counterparty}}",
		Eyebrow: "Contestação", Title: "Contestação **autorizada**.",
		Lead:        "{{.actor}} autorizou o envio com segundo fator. O envio em si continua sendo um ato humano: nada sai sozinho.",
		ActionLabel: "Abrir a contestação",
		Vars:        []string{"counterparty", "actor"},
	},
	{
		Key: "dispute.submitted", Category: CategoryDispute, Accent: AccentCold,
		Subject: "Contestação enviada a {{.counterparty}}",
		Eyebrow: "Contestação", Title: "Contestação **enviada**.",
		Lead:        "O dossiê foi enviado à contraparte. A partir daqui, cada resposta e prazo é registrado como evento no histórico.",
		ActionLabel: "Acompanhar",
		Vars:        []string{"counterparty"},
	},
	{
		Key: "dispute.event", Category: CategoryDispute, Accent: AccentCold,
		Subject: "Resposta registrada na contestação de {{.counterparty}}",
		Eyebrow: "Contestação", Title: "A contraparte **respondeu**.",
		Lead:        "O evento entrou no histórico da contestação, com data e autor do registro.",
		ActionLabel: "Ler o histórico",
		Vars:        []string{"counterparty"},
	},
	{
		Key: "dispute.recovered", Category: CategoryDispute, Accent: AccentOK,
		Subject: "Valor recuperado: {{.amount}}",
		Eyebrow: "Recuperação", Title: "**{{.amount}}** de volta ao caixa.",
		Lead:        "O valor foi registrado como recuperado e está vinculado ao comprovante que o demonstra.",
		ActionLabel: "Ver a recuperação",
		Note:        "Valor recuperado entra apenas com comprovante vinculado. É o que permite afirmar ao cliente, com documento, quanto a operação devolveu.",
		Vars:        []string{"amount"},
	},
}

var catalog = func() map[string]Template {
	index := make(map[string]Template, len(templates))
	for _, tpl := range templates {
		index[tpl.Key] = tpl
	}
	return index
}()

func Catalog() []Template {
	out := append([]Template(nil), templates...)
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func Lookup(key string) (Template, bool) {
	tpl, ok := catalog[key]
	return tpl, ok
}
