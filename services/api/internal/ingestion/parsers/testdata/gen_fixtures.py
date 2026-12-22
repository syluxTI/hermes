# Gera os fixtures sintéticos dos leitores (dados fictícios, só para teste).
# Uso: python gen_fixtures.py <diretório testdata>
import datetime
import os
import sys

out = sys.argv[1]


def write(name, data):
    path = os.path.join(out, name)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f:
        f.write(data)


# ---------------------------------------------------------------- OFX

sgml_1252 = """OFXHEADER:100
DATA:OFXSGML
VERSION:102
SECURITY:NONE
ENCODING:USASCII
CHARSET:1252
COMPRESSION:NONE
OLDFILEUID:NONE
NEWFILEUID:NONE

<OFX>
<SIGNONMSGSRSV1>
<SONRS>
<STATUS>
<CODE>0
<SEVERITY>INFO
</STATUS>
<DTSERVER>20261231235959[-3:BRT]
<LANGUAGE>POR
<FI>
<ORG>Banco Fictício S.A.
<FID>999
</FI>
</SONRS>
</SIGNONMSGSRSV1>
<BANKMSGSRSV1>
<STMTTRNRS>
<TRNUID>1001
<STATUS>
<CODE>0
<SEVERITY>INFO
</STATUS>
<STMTRS>
<CURDEF>BRL
<BANKACCTFROM>
<BANKID>0999
<BRANCHID>0001-9
<ACCTID>0012345-6
<ACCTTYPE>CHECKING
</BANKACCTFROM>
<BANKTRANLIST>
<DTSTART>20261201000000[-3:BRT]
<DTEND>20261231000000[-3:BRT]

<STMTTRN>
<TRNTYPE>CREDIT
<DTPOSTED>20261201120000[-3:BRT]
<TRNAMT>1500.00
<FITID>202612010001
<CHECKNUM>000123
<REFNUM>REF-77
<NAME>Padaria São João
<MEMO>PIX RECEBIDO - JOSÉ CONCEIÇÃO & FILHOS
</STMTTRN>
<STMTTRN>
<TRNTYPE>DEBIT
<DTPOSTED>20261202
<TRNAMT>   -0.01
<FITID>202612020001
<MEMO>TARIFA MANUTENÇÃO C&amp;A  
</STMTTRN>
<STMTTRN>
<TRNTYPE>XFER</TRNTYPE>
<DTPOSTED>20261215093045.123[-3:BRT]</DTPOSTED>
<TRNAMT>-99999999999999.99</TRNAMT>
<FITID>202612150001</FITID>
<MEMO>TED ENVIADA – AÇÃO JUDICIAL</MEMO>
</STMTTRN>
<STMTTRN>
<TRNTYPE>FEE
<DTPOSTED>20261220000000[0:GMT]
<TRNAMT>-12.345678
<FITID>202612200001
<MEMO>
<NAME>IOF
</STMTTRN>
</BANKTRANLIST>
<LEDGERBAL>
<BALAMT>-98765.43
<DTASOF>20261231000000[-3:BRT]
</LEDGERBAL>
</STMTRS>
</STMTTRNRS>
</BANKMSGSRSV1>
</OFX>
"""
write("ofx/sgml_1252.ofx", sgml_1252.replace("\n", "\r\n").encode("cp1252"))

single_line = (
    "OFXHEADER:100 DATA:OFXSGML VERSION:102 SECURITY:NONE ENCODING:USASCII CHARSET:1252 "
    "COMPRESSION:NONE OLDFILEUID:NONE NEWFILEUID:NONE "
    "<OFX><SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20261210"
    "<LANGUAGE>POR</SONRS></SIGNONMSGSRSV1><BANKMSGSRSV1><STMTTRNRS><TRNUID>1<STATUS><CODE>0"
    "<SEVERITY>INFO</STATUS><STMTRS><CURDEF>BRL<BANKACCTFROM><BANKID>341<ACCTID>98765"
    "<ACCTTYPE>SAVINGS</BANKACCTFROM><BANKTRANLIST><DTSTART>20261201<DTEND>20261210"
    "<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20261205<TRNAMT>-250.10<FITID>A1<MEMO>COMPRA CARTAO"
    "</STMTTRN><STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20261206103000<TRNAMT>+300<FITID>A2"
    "<MEMO>DEPOSITO</STMTTRN></BANKTRANLIST><LEDGERBAL><BALAMT>49.90<DTASOF>20261210"
    "</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
)
write("ofx/sgml_single_line.ofx", single_line.encode("ascii"))

xml_211 = """<?xml version="1.0" encoding="UTF-8" standalone="no"?>
<?OFX OFXHEADER="200" VERSION="211" SECURITY="NONE" OLDFILEUID="NONE" NEWFILEUID="NONE"?>
<OFX>
  <SIGNONMSGSRSV1>
    <SONRS>
      <STATUS><CODE>0</CODE><SEVERITY>INFO</SEVERITY></STATUS>
      <DTSERVER>20261231120000.000[-03:00]</DTSERVER>
      <LANGUAGE>POR</LANGUAGE>
      <FI><ORG>Cooperativa Fictícia</ORG><FID>7777</FID></FI>
    </SONRS>
  </SIGNONMSGSRSV1>
  <BANKMSGSRSV1>
    <STMTTRNRS>
      <TRNUID>0</TRNUID>
      <STATUS><CODE>0</CODE><SEVERITY>INFO</SEVERITY></STATUS>
      <STMTRS>
        <CURDEF>BRL</CURDEF>
        <BANKACCTFROM>
          <BANKID>756</BANKID>
          <BRANCHID>4321</BRANCHID>
          <ACCTID>556677-8</ACCTID>
          <ACCTTYPE>CHECKING</ACCTTYPE>
        </BANKACCTFROM>
        <BANKTRANLIST>
          <DTSTART>20261201000000[-03:00]</DTSTART>
          <DTEND>20261231235959[-03:00]</DTEND>
          <STMTTRN>
            <TRNTYPE>CREDIT</TRNTYPE>
            <DTPOSTED>20261203101500[-03:00]</DTPOSTED>
            <TRNAMT>2500.00</TRNAMT>
            <FITID>X-0001</FITID>
            <PAYEE><NAME>Comércio de Móveis Ltda</NAME><CITY>São Paulo</CITY></PAYEE>
            <BANKACCTTO><BANKID>001</BANKID><ACCTID>111</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTTO>
            <MEMO><![CDATA[Liquidação <boleto> & juros]]></MEMO>
          </STMTTRN>
          <STMTTRN>
            <TRNTYPE>DEBIT</TRNTYPE>
            <DTPOSTED>20261204</DTPOSTED>
            <TRNAMT>-80.5</TRNAMT>
            <FITID>X-0002</FITID>
            <NAME>Posto &lt;Avenida&gt;</NAME>
            <MEMO></MEMO>
          </STMTTRN>
        </BANKTRANLIST>
        <LEDGERBAL><BALAMT>2419.50</BALAMT><DTASOF>20261231235959[-03:00]</DTASOF></LEDGERBAL>
        <AVAILBAL><BALAMT>2419.50</BALAMT><DTASOF>20261231235959[-03:00]</DTASOF></AVAILBAL>
      </STMTRS>
    </STMTTRNRS>
  </BANKMSGSRSV1>
</OFX>
"""
write("ofx/xml_211.ofx", xml_211.encode("utf-8"))

multi = """OFXHEADER:100
DATA:OFXSGML
VERSION:102
SECURITY:NONE
ENCODING:USASCII
CHARSET:1252
COMPRESSION:NONE
OLDFILEUID:NONE
NEWFILEUID:NONE

<OFX>
<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20261130120000[-3:BRT]<LANGUAGE>POR</SONRS></SIGNONMSGSRSV1>
<BANKMSGSRSV1>
<STMTTRNRS><TRNUID>1<STATUS><CODE>0<SEVERITY>INFO</STATUS>
<STMTRS><CURDEF>BRL
<BANKACCTFROM><BANKID>033<BRANCHID>1111<ACCTID>10001<ACCTTYPE>CHECKING</BANKACCTFROM>
<BANKTRANLIST><DTSTART>20261101[-3:BRT]<DTEND>20261130[-3:BRT]
<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20261105[-3:BRT]<TRNAMT>100.00<FITID>C1-1<MEMO>CONTA UM</STMTTRN>
</BANKTRANLIST>
<LEDGERBAL><BALAMT>100.00<DTASOF>20261130[-3:BRT]</LEDGERBAL>
</STMTRS></STMTTRNRS>
<STMTTRNRS><TRNUID>2<STATUS><CODE>0<SEVERITY>INFO</STATUS>
<STMTRS><CURDEF>USD
<BANKACCTFROM><BANKID>033<BRANCHID>1111<ACCTID>10002<ACCTTYPE>SAVINGS</BANKACCTFROM>
<BANKTRANLIST><DTSTART>20261101[-3:BRT]<DTEND>20261130[-3:BRT]
<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20261106[-3:BRT]<TRNAMT>-20.00<FITID>C2-1<MEMO>CONTA DOIS</STMTTRN>
<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20261107[-3:BRT]<TRNAMT>-30.00<FITID>C2-2<MEMO>CONTA DOIS B</STMTTRN>
</BANKTRANLIST>
<LEDGERBAL><BALAMT>-50.00<DTASOF>20261130[-3:BRT]</LEDGERBAL>
</STMTRS></STMTTRNRS>
</BANKMSGSRSV1>
<CREDITCARDMSGSRSV1>
<CCSTMTTRNRS><TRNUID>3<STATUS><CODE>0<SEVERITY>INFO</STATUS>
<CCSTMTRS><CURDEF>BRL
<CCACCTFROM><ACCTID>4111********1111</CCACCTFROM>
<BANKTRANLIST><DTSTART>20261101[-3:BRT]<DTEND>20261130[-3:BRT]
<STMTTRN><TRNTYPE>PAYMENT<DTPOSTED>20261110[-3:BRT]<TRNAMT>-459.90<FITID>CC-1<MEMO>LOJA ONLINE 01/03</STMTTRN>
<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20261112[-3:BRT]<TRNAMT>459.90<FITID>CC-2<MEMO>ESTORNO</STMTTRN>
<STMTTRN><TRNTYPE>PAYMENT<DTPOSTED>20261113[-3:BRT]<TRNAMT>-10.00<FITID>CC-3<MEMO>ANUIDADE</STMTTRN>
</BANKTRANLIST>
<LEDGERBAL><BALAMT>-10.00<DTASOF>20261130[-3:BRT]</LEDGERBAL>
</CCSTMTRS></CCSTMTTRNRS>
</CREDITCARDMSGSRSV1>
</OFX>
"""
write("ofx/multi_account.ofx", multi.encode("cp1252"))

quirks = """OFXHEADER:100
DATA:OFXSGML
VERSION:102
SECURITY:NONE
ENCODING:USASCII
CHARSET:1252
COMPRESSION:NONE
OLDFILEUID:NONE
NEWFILEUID:NONE
<OFX>
<BANKMSGSRSV1><STMTTRNRS><STMTRS>
<CURDEF>BRL
<BANKACCTFROM><BANKID>237<ACCTID>555</BANKACCTFROM>
<BANKTRANLIST>
<DTSTART>20261201
<DTEND>20261231
<STMTTRN>
<TRNTYPE>DEBIT
<DTPOSTED>20261201
<TRNAMT>-1234,56
<FITID>DUP-1
<MEMO>VIRGULA DECIMAL
</STMTTRN>
<STMTTRN>
<TRNTYPE>DEBIT
<DTPOSTED>20261202
<TRNAMT>-1.234,56
<FITID>DUP-1
<MEMO>MILHAR E VIRGULA
</STMTTRN>
<STMTTRN>
<TRNTYPE>CREDIT
<DTPOSTED>20261332
<TRNAMT>10.00
<MEMO>DATA INVALIDA SEM FITID
</STMTTRN>
<STMTTRN>
<TRNTYPE>CREDIT
<DTPOSTED>00000000
<TRNAMT>abc
<FITID>
<MEMO>VALOR NAO NUMERICO
<STMTTRN>
<TRNTYPE>OTHER
<DTPOSTED>20261205120000[-3:BRT]
<TRNAMT>5,5
<FITID>OK-5
<MEMO>PRIMEIRO MEMO
<MEMO>SEGUNDO MEMO
</STMTTRN>
</BANKTRANLIST>
<LEDGERBAL><BALAMT>1.000,00<DTASOF>20261231</LEDGERBAL>
</STMTRS></STMTTRNRS></BANKMSGSRSV1>
</OFX>
"""
write("ofx/quirks.ofx", quirks.encode("ascii"))

full = sgml_1252.replace("\n", "\r\n").encode("cp1252")
write("ofx/truncated.ofx", full[: full.index(b"202612150001") + 5])

# Declara UTF-8, mas os bytes são Windows-1252.
bad_utf8 = sgml_1252.replace("ENCODING:USASCII", "ENCODING:UTF-8").replace("CHARSET:1252", "CHARSET:NONE")
write("ofx/declares_utf8_is_1252.ofx", bad_utf8.encode("cp1252"))
# Declara 1252, mas os bytes são UTF-8.
write("ofx/declares_1252_is_utf8.ofx", sgml_1252.encode("utf-8"))
# UTF-8 com BOM e espaços antes do cabeçalho.
write("ofx/bom_spaces.ofx", b"\xef\xbb\xbf\r\n  \r\n" + sgml_1252.replace("CHARSET:1252", "CHARSET:NONE").replace("ENCODING:USASCII", "ENCODING:UTF-8").encode("utf-8"))
# Só o corpo, sem cabeçalho.
write("ofx/no_header.ofx", sgml_1252[sgml_1252.index("<OFX>"):].encode("cp1252"))
# Extrato de investimento: reconhecido, não suportado.
write("ofx/investment.ofx", b"OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n<OFX><INVSTMTMSGSRSV1><INVSTMTTRNRS><INVSTMTRS><CURDEF>BRL</INVSTMTRS></INVSTMTTRNRS></INVSTMTMSGSRSV1></OFX>")
write("ofx/no_statement.ofx", b"OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n<OFX><SIGNONMSGSRSV1><SONRS><STATUS><CODE>15500<SEVERITY>ERROR<MESSAGE>Senha invalida</STATUS></SONRS></SIGNONMSGSRSV1></OFX>")

# ---------------------------------------------------------------- CSV

semi = """Data;Histórico;Documento;Valor;Saldo
01/12/2026;PIX RECEBIDO JOAO;000123;1.500,00;1.500,00
02/12/2026;TARIFA PACOTE;;-35,90;1.464,10
03/12/2026;COMPRA CARTAO, LOJA 12;778899;-0,01;1.464,09
04/12/2026;TED ENVIADA;A-1;-99.999.999.999.999,99;-99.999.999.998.535,90
"""
write("csv/semicolon_decimal_comma.csv", semi.encode("utf-8"))

# Sem cabeçalho e com uma vírgula decimal por linha: a vírgula não pode ganhar.
write("csv/semicolon_no_header.csv", b"01/12/2026;PIX;10,50\n02/12/2026;TED;20,75\n03/12/2026;DOC;30,00\n")

comma = '''date,description,amount,"balance, after"
2026-12-01,"Supermercado ""Bom Preço"", filial 3",-152.30,847.70
2026-12-02,Salary,3500.00,4347.70
2026-12-03,"Transfer; ref 99",-100,4247.70
'''
write("csv/comma_quoted.csv", comma.replace("\n", "\r\n").encode("utf-8"))

tab = "Data\tDescrição\tValor\n01/12/2026\tVenda 1; à vista\t10,00\n02/12/2026\tVenda 2, parcelada\t20,00\n"
write("csv/tab.tsv", tab.encode("utf-8"))

pipe = "NSU|Data|Bandeira|Bruto|Taxa|Líquido\n000111|01/12/2026|VISA|100,00|2,49|97,51\n000112|01/12/2026|ELO|59,90|1,49|58,41\n"
write("csv/pipe.txt", pipe.encode("utf-8"))

write("csv/utf8_bom.csv", b"\xef\xbb\xbf" + "Data;Descrição;Valor\n01/12/2026;Pão de Açúcar;-10,00\n".encode("utf-8"))
write("csv/win1252.csv", "Data;Histórico;Valor\r\n01/12/2026;Liquidação de título – João;-10,00\r\n02/12/2026;Crédito “especial” €;5,00\r\n".encode("cp1252"))
write("csv/utf16le.csv", b"\xff\xfe" + "Data\tDescrição\tValor\r\n01/12/2026\tAção\t1,00\r\n".encode("utf-16-le"))
write("csv/utf16be_nobom.csv", "Data;Descricao;Valor\r\n01/12/2026;Teste;1,00\r\n02/12/2026;Outro;2,00\r\n".encode("utf-16-be"))

preamble = """Banco Fictício S.A.
Extrato de conta corrente
Agência;Conta
0001;12345-6
Período: 01/12/2026 a 31/12/2026

Data;Histórico;Docto.;Crédito (R$);Débito (R$);Saldo (R$)
01/12/2026;SALDO ANTERIOR;;;;1.000,00
02/12/2026;PIX RECEBIDO;998877;250,00;;1.250,00
03/12/2026;PAGAMENTO BOLETO;112233;;100,00;1.150,00

Total de créditos;;;250,00;;
Total de débitos;;;;100,00;
Saldo final em 31/12/2026;;;;;1.150,00
"""
write("csv/preamble_footer.csv", preamble.replace("\n", "\r\n").encode("utf-8"))

multiline = 'Data;Descrição;Valor\n01/12/2026;"Linha um\nlinha dois\r\nlinha três";10,00\n02/12/2026;Normal;20,00\n'
write("csv/multiline.csv", multiline.encode("utf-8"))

bad_quotes = (
    'Data;Descrição;Valor\n'
    '01/12/2026;"JOAO "ZE" SILVA";10,00\n'
    '02/12/2026;Tubo 5" PVC;20,00\n'
    '03/12/2026;"aspas que nunca fecham;30,00\n'
    '04/12/2026;Normal;40,00\n'
)
write("csv/bad_quotes.csv", bad_quotes.encode("utf-8"))

irregular = "Data;Descrição;Valor\n01/12/2026;A;1,00\n02/12/2026;B\n03/12/2026;C;3,00;extra;mais\n;;\n\n04/12/2026;D;4,00\n"
write("csv/irregular.csv", irregular.encode("utf-8"))

write("csv/header_only.csv", "Data;Descrição;Valor\n".encode("utf-8"))
write("csv/empty.csv", b"")
write("csv/blank.csv", b"\xef\xbb\xbf  \r\n\r\n \t \n")
write("csv/no_delimiter.txt", "primeira linha de texto\nsegunda linha\nterceira\n".encode("utf-8"))
write("csv/sep_hint.csv", "sep=,\nData,Valor\n01/12/2026,10\n02/12/2026,20\n".encode("utf-8"))
write("csv/control_chars.csv", "Data;Descri\x00ção;Valor\n01/12/2026;  com\x07 controle\u00a0 ;1,00\n".encode("utf-8"))

# Enganos de extensão.
write("mismatch/csv_content.xls", semi.encode("cp1252"))
html = """<html>
<head><meta http-equiv="Content-Type" content="text/html; charset=iso-8859-1"><style>td { color: red; }</style></head>
<body>
<table border="1">
  <tr><td colspan="4"><b>Extrato de Movimentação</b></td></tr>
  <tr><th>Data</th><th>Histórico</th><th>Valor&nbsp;(R$)</th><th>Saldo</th></tr>
  <tr><td>01/12/2026</td><td>Crédito de <i>sal&aacute;rio</i><br>ref. 11/2026</td><td align="right">3.500,00</td><td>3.500,00</td></tr>
  <tr><td>02/12/2026</td><td>Compra  no
      cartão &amp; saque</td><td>-120,50</td><td>3.379,50</td></tr>
  <tr><td></td><td></td><td></td><td></td></tr>
  <tr><td>03/12/2026<td>Linha sem fechamento<td>-1,00<td>3.378,50
</table>
<script>var x = "<table><tr><td>falso</td></tr></table>";</script>
</body>
</html>
"""
write("mismatch/html_table.xls", html.encode("cp1252"))
write("mismatch/html_no_table.xls", b"<html><body><p>Sessao expirada. Faca login novamente.</p></body></html>")
write("mismatch/spreadsheetml.xls", b'<?xml version="1.0"?>\n<?mso-application progid="Excel.Sheet"?>\n<Workbook xmlns="urn:schemas-microsoft-com:office:spreadsheet"><Worksheet><Table><Row><Cell><Data>1</Data></Cell></Row></Table></Worksheet></Workbook>')

# ---------------------------------------------------------------- XLS (BIFF8 real, via xlwt)

try:
    import xlwt
except ImportError:
    print("xlwt indisponível: fixtures XLS não gerados")
    sys.exit(0)

wb = xlwt.Workbook(encoding="utf-8")
ws = wb.add_sheet("Extrato")
date_style = xlwt.easyxf(num_format_str="DD/MM/YYYY")
datetime_style = xlwt.easyxf(num_format_str="DD/MM/YYYY HH:MM:SS")
money_style = xlwt.easyxf(num_format_str="#,##0.00")
time_style = xlwt.easyxf(num_format_str="HH:MM")

ws.write_merge(0, 0, 0, 4, "Banco Fictício S.A. – Extrato de conta")
ws.write(1, 0, "Período")
ws.write(1, 1, "dezembro de 2026")
headers = ["Data", "Histórico", "Valor", "Saldo", "Conferido"]
for i, h in enumerate(headers):
    ws.write(3, i, h)
ws.write(4, 0, datetime.date(2026, 12, 1), date_style)
ws.write(4, 1, "PIX RECEBIDO JOSÉ")
ws.write(4, 2, 1234.56, money_style)
ws.write(4, 3, xlwt.Formula("C5*1"), money_style)
ws.write(4, 4, True)
ws.write(5, 0, datetime.datetime(2026, 12, 2, 14, 30, 0), datetime_style)
ws.write(5, 1, "TARIFA")
ws.write(5, 2, -0.01, money_style)
ws.write(5, 3, 1234.55)
ws.write(5, 4, False)
ws.write(6, 0, datetime.date(2026, 12, 31), date_style)
ws.write(6, 1, "VALOR GRANDE")
ws.write(6, 2, -99999999999999.99)
ws.write(6, 3, 0.1 + 0.2)
ws.write(7, 0, datetime.date(2026, 12, 31), date_style)
ws.write(7, 1, "SEIS CASAS")
ws.write(7, 2, 12.345678)
ws.write(7, 3, 100)
ws.write(7, 4, 1234567.89)
ws.write(8, 1, "TEXTO DE FÓRMULA")
ws.write(8, 2, xlwt.Formula('"abc"&"def"'))
ws.write(8, 3, xlwt.Formula("1/0"))
ws.write(8, 4, datetime.time(9, 15), time_style)
ws.write(12, 0, "Total")
ws.write(12, 2, 3)

ws2 = wb.add_sheet("Taxas")
ws2.write(0, 0, "Bandeira")
ws2.write(0, 1, "Taxa")
ws2.write(1, 0, "VISA")
ws2.write(1, 1, 0.0249)
ws2.write(2, 0, "ELO")
ws2.write(2, 1, 0.0149)

ws3 = wb.add_sheet("Oculta")
ws3.write(0, 0, "não deve aparecer")
ws3.visibility = 1

wb.add_sheet("Vazia")
os.makedirs(os.path.join(out, "xls"), exist_ok=True)
wb.save(os.path.join(out, "xls", "extrato.xls"))

# Pasta com muitos textos longos, para forçar a tabela de textos a se estender por CONTINUE.
wb = xlwt.Workbook(encoding="utf-8")
ws = wb.add_sheet("Textos")
ws.write(0, 0, "Código")
ws.write(0, 1, "Descrição")
for i in range(1, 601):
    ws.write(i, 0, i)
    # alterna texto ASCII (comprimido) e texto com acento (UTF-16) para cruzar fronteiras
    base = ("Lançamento número %04d " % i) if i % 2 else ("Lancamento numero %04d " % i)
    ws.write(i, 1, base + ("x" * (i % 50)) + (" ção" if i % 3 == 0 else " fim"))
wb.save(os.path.join(out, "xls", "textos_longos.xls"))

# Sistema de datas de 1904.
wb = xlwt.Workbook(encoding="utf-8")
wb.dates_1904 = True
ws = wb.add_sheet("Plan1")
ws.write(0, 0, "Data")
ws.write(0, 1, "Valor")
ws.write(1, 0, datetime.date(2026, 12, 31), date_style)
ws.write(1, 1, 10.5)
wb.save(os.path.join(out, "xls", "datas_1904.xls"))
print("fixtures gerados")
