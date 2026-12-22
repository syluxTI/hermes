package integrations

import (
	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/asaas"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/contaazul"
)

// DefaultRegistry monta o catálogo da instância: os adaptadores implementados e os provedores que
// existem só como investigação ou como previsão. Nenhum deles nasce conectado.
func DefaultRegistry() *provider.Registry {
	return DefaultRegistryWith(contaazul.New(contaazul.Options{}), asaas.New(asaas.Options{}))
}

// DefaultRegistryWith monta o mesmo catálogo com os adaptadores dados. Os testes o usam para apontar
// os adaptadores reais para emuladores.
func DefaultRegistryWith(adapters ...provider.Adapter) *provider.Registry {
	r := provider.NewRegistry()
	for _, adapter := range adapters {
		r.Register(adapter)
	}
	for _, d := range []provider.Descriptor{
		withoutAdapter("pluggy", "Pluggy", "Agregador Open Finance", provider.ImplInvestigated,
			"Conexão a contas bancárias por meio de agregador autorizado.",
			"Somente investigação documentada: viabilidade condicionada a contrato, credenciais e análise regulatória. Não há adaptador.",
			"https://docs.pluggy.ai/"),
		withoutAdapter("belvo", "Belvo", "Agregador Open Finance", provider.ImplInvestigated,
			"Conexão a contas bancárias por meio de agregador autorizado.",
			"Somente investigação documentada: viabilidade condicionada a contrato, certificação com o provedor e análise regulatória. Não há adaptador.",
			"https://developers.belvo.com/"),
		withoutAdapter("openfinance", "Open Finance Brasil (acesso direto)", "Ecossistema regulado", provider.ImplInvestigated,
			"Participação direta no ecossistema regulado pelo Banco Central.",
			"Investigado e considerado inviável como participação direta: exige instituição autorizada pelo Banco Central. Não há adaptador.",
			"https://openfinancebrasil.org.br/"),
		withoutAdapter("stripe", "Stripe", "Gateway de pagamento", provider.ImplNotInvestigated,
			"Gateway de pagamento.", "Previsto para fase posterior: sem investigação documentada e sem adaptador.", ""),
		withoutAdapter("mercadopago", "Mercado Pago", "Gateway e intermediador", provider.ImplNotInvestigated,
			"Gateway e intermediador de pagamento.", "Previsto para fase posterior: sem investigação documentada e sem adaptador.", ""),
		withoutAdapter("pagarme", "Pagar.me", "Gateway e adquirência", provider.ImplNotInvestigated,
			"Gateway e adquirência.", "Previsto para fase posterior: sem investigação documentada e sem adaptador.", ""),
	} {
		r.Describe(d)
	}
	return r
}

func withoutAdapter(key, name, category, implementation, description, note, docs string) provider.Descriptor {
	reason := "Não há adaptador para este provedor: " + note
	unavailable := map[string]string{}
	for _, capability := range provider.CapabilityKeys {
		unavailable[capability] = reason
	}
	d := provider.Descriptor{
		Key: key, Name: name, Category: category, Description: description,
		Implementation: implementation, ImplementationNote: note, DocsURL: docs,
		Credentials:  []provider.CredentialSpec{},
		Settings:     []provider.Field{},
		Capabilities: provider.Caps(nil, unavailable),
		Resources:    []provider.ResourceSpec{},
	}
	if implementation == provider.ImplInvestigated {
		d.InvestigatedAt = "2026-12-22"
	}
	return d
}
