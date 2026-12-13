package destinations

import "strings"

type country struct {
	name     string
	lon, lat float64 // where its line is drawn to: a main approach
}

// Countries outside the Baltic share the Skagen point, the way out past Denmark.
const skagenLon, skagenLat = 10.9, 57.9

func beyond(name string) country { return country{name, skagenLon, skagenLat} }

// Countries a ship in these waters plausibly names.
var countries = map[string]country{
	"FI": {"Finland", 24.9, 60.1}, "SE": {"Sweden", 18.6, 59.2}, "EE": {"Estonia", 24.8, 59.5},
	"LV": {"Latvia", 24.0, 57.1}, "LT": {"Lithuania", 21.0, 55.7}, "RU": {"Russia", 29.6, 59.95},
	"PL": {"Poland", 18.8, 54.5}, "DE": {"Germany", 11.2, 54.2}, "DK": {"Denmark", 12.7, 55.6},
	"NO": {"Norway", 10.6, 59.0},
	"NL": beyond("Netherlands"), "BE": beyond("Belgium"), "GB": beyond("United Kingdom"),
	"FR": beyond("France"), "ES": beyond("Spain"), "PT": beyond("Portugal"), "IE": beyond("Ireland"),
	"IS": beyond("Iceland"), "IT": beyond("Italy"), "GR": beyond("Greece"), "TR": beyond("Turkey"),
	"EG": beyond("Egypt"), "MA": beyond("Morocco"), "US": beyond("United States"),
	"CA": beyond("Canada"), "BR": beyond("Brazil"), "CN": beyond("China"), "SG": beyond("Singapore"),
	"IN": beyond("India"), "SA": beyond("Saudi Arabia"), "AE": beyond("United Arab Emirates"),
	"DZ": beyond("Algeria"), "NG": beyond("Nigeria"), "ZA": beyond("South Africa"),
}

// A five-letter word can look like a port code by accident (INKOO is not in India), so codes written
// without a space are trusted only for the countries seen here every day.
var nearby = []string{"FI", "SE", "EE", "LV", "LT", "RU", "PL", "DE", "DK", "NO", "NL", "BE", "GB", "FR", "ES", "PT"}

// Port names per country, one word each; the names of several words are in multiWord.
var ports = []struct{ code, names string }{
	{"FI", "HELSINKI TURKU RAUMA PORI KOTKA HAMINA HANKO INKOO PORVOO SKOLDVIK KILPILAHTI NAANTALI UUSIKAUPUNKI OULU " +
		"KEMI TORNIO RAAHE KOKKOLA PIETARSAARI VAASA KASKINEN KRISTIINANKAUPUNKI LOVIISA VALKO MARIEHAMN LANGNAS " +
		"PARGAS PARAINEN TAMMISAARI SAVONLINNA LAPPEENRANTA PANSIO VUOSAARI ECKERO KALAJOKI MUSTOLA"},
	{"SE", "STOCKHOLM GOTEBORG GOTHENBURG MALMO HELSINGBORG NORRKOPING GAVLE SUNDSVALL UMEA LULEA KAPELLSKAR " +
		"NYNASHAMN OXELOSUND VISBY TRELLEBORG KARLSHAMN KARLSKRONA HUSUM SKELLEFTEA PITEA ORNSKOLDSVIK GRISSLEHAMN"},
	{"EE", "TALLINN TALLIN MUUGA PALDISKI SILLAMAE KUNDA PARNU HUNDIPEA VANASADAM"},
	{"LV", "RIGA VENTSPILS LIEPAJA"}, {"LT", "KLAIPEDA BUTINGE"},
	{"RU", "ST PETERSBURG ST.PETERSBURG SAINT PETERSBURG UST LUGA UST-LUGA USTLUGA PRIMORSK VYSOTSK VYBORG " +
		"KALININGRAD KRONSTADT BRONKA"},
	{"PL", "GDANSK GDYNIA SZCZECIN SWINOUJSCIE POLICE KOLOBRZEG"},
	{"DE", "HAMBURG KIEL LUBECK LUEBECK TRAVEMUNDE TRAVEMUENDE ROSTOCK WISMAR BREMEN BREMERHAVEN BRUNSBUTTEL " +
		"BRUNSBUETTEL WILHELMSHAVEN EMDEN STRALSUND SASSNITZ MUKRAN RENDSBURG"},
	{"DK", "COPENHAGEN KOBENHAVN AARHUS ARHUS FREDERICIA KALUNDBORG SKAGEN ESBJERG AALBORG ALBORG KOGE RONNE " +
		"GEDSER RODBY FREDERIKSHAVN"},
	{"NO", "OSLO BERGEN STAVANGER KRISTIANSAND TRONDHEIM MONGSTAD NARVIK TROMSO TROMSOE AALESUND ALESUND RORVIK FLORO " +
		"FREDRIKSTAD TANANGER KRISTIANSUND HARSTAD SVOLVAER BODO BODOE KRAGERO FARSUND NAMSOS HAUGESUND MOLDE " +
		"HAMMERFEST KIRKENES LARVIK DRAMMEN MOSS PORSGRUNN BREVIK EGERSUND MALOY SANDNESSJOEN BRONNOYSUND"},
	{"NL", "ROTTERDAM AMSTERDAM TERNEUZEN VLISSINGEN"}, {"BE", "ANTWERP ANTWERPEN GHENT GENT ZEEBRUGGE"},
	{"GB", "IMMINGHAM HULL LONDON TILBURY"}, {"TR", "TURKEY ISTANBUL"}, {"FR", "ROUEN DUNKERQUE DUNKIRK LE HAVRE"},
}

// Looked for anywhere in the text, the longest first.
var multiWord = []string{"SAINT PETERSBURG", "ST PETERSBURG", "UST LUGA", "LE HAVRE"}

var portCountry = func() map[string]string {
	found := map[string]string{}
	for _, entry := range ports {
		for _, name := range strings.Fields(entry.names) {
			found[name] = entry.code
		}
	}
	found["ST PETERSBURG"], found["SAINT PETERSBURG"], found["UST LUGA"], found["LE HAVRE"] = "RU", "RU", "RU", "FR"
	return found
}()
