package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"cholobangladesh-server/internal/config"
	hdomain "cholobangladesh-server/internal/modules/hotel/domain"
	hservice "cholobangladesh-server/internal/modules/hotel/service"
	"cholobangladesh-server/internal/modules/user/domain"
	"cholobangladesh-server/internal/modules/user/repository"
	"cholobangladesh-server/pkg/jsonb"
	"cholobangladesh-server/pkg/password"
	"cholobangladesh-server/pkg/phone"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ------------------------------------------------------------------ demo hotels
//
// 12 fictional hotels across Bangladesh's tourist areas (10 live, 1 waiting for verification,
// 1 draft), each with its own hotel account, photos, room types (with photos), support team,
// and — for the first hotels — demo bookings, payments, a payout and reviews so every
// dashboard has data. Photos are royalty-free Unsplash images.

func unsplash(id string) string {
	return "https://images.unsplash.com/photo-" + id + "?auto=format&fit=crop&w=1600&q=80"
}

var (
	exteriorPhotos = []string{"1566073771259-6a8506099945", "1520250497591-112f2f40a3f4", "1571896349842-33c89424de2d",
		"1542314831-068cd1dbfeeb", "1551882547-ff40c63fe5fa", "1596394516093-501ba68a0ba6", "1584132967334-10e028bd69f7",
		"1540541338287-41700207dee6", "1445019980597-93fa8acb246c", "1455587734955-081b22074882", "1517840901100-8179e982acb7",
		"1499793983690-e29da59ef1c2", "1559599101-f09722fb4948", "1568084680786-a84f91d1153c", "1580587771525-78b9dba3b914",
		"1602002418082-a4443e081dd1", "1561501900-3701fa6a0864", "1600011689032-8b628b8a8747", "1596436889106-be35e843f974"}
	commonPhotos = []string{"1564501049412-61c2a3083791", "1414235077428-338989a2e8c0", "1544161515-4ab6ce6db874"}
	roomPhotos   = []string{"1582719478250-c89cae4dc85b", "1611892440504-42a792e24d32", "1590490360182-c33d57733427",
		"1618773928121-c32242e63f39", "1631049307264-da0ec9d70304", "1578683010236-d716f9a3f461", "1505693416388-ac5ce068fe85",
		"1522771739844-6a9f6d5f14af", "1595576508898-0ad5c879a061", "1563911302283-d2bc129e7570", "1591088398332-8a7791972843",
		"1629140727571-9b5c6f6267b4", "1615460549969-36fa19521a4f", "1586611292717-f828b167408c", "1584622650111-993a426fbf0a",
		"1615874959474-d609969a20ed", "1560448204-e02f11c3d0e2", "1519449556851-5720b33024e7"}
)

type seedRoom struct {
	Name, Category, Guest, Bed, View string
	Adults, Children, Size           int
	Price, Weekend, Total            int
	Breakfast                        bool
	Services                         []string
	Desc                             string
}

type seedHotel struct {
	Owner, OwnerName, Username, Phone string
	Name, Headline, Type              string
	Stars                             int
	Spots                             []string // tourist spot slugs; the first one decides district / division
	Distances                         []float64
	Address                           string
	Lat, Lng                          float64
	Amenities                         []string
	Description                       string
	Status                            string
	Featured                          bool
	Rooms                             []seedRoom
}

var defaultServices = []string{"ac", "tv", "wifi", "hot_water", "attached_bath", "toiletries", "daily_housekeeping"}

var seedHotels = []seedHotel{
	{Owner: "oceanbreeze.hotel@example.com", OwnerName: "Kamal Hossain", Username: "oceanbreeze_coxs", Phone: "01711200001",
		Name: "Ocean Breeze Resort & Spa", Headline: "Beachfront 5-star resort on Kolatoli beach with an infinity pool",
		Type: "resort", Stars: 5, Spots: []string{"coxs-bazar-sea-beach", "saint-martins-island"}, Distances: []float64{0.2, 38},
		Address: "Kolatoli Marine Drive, Cox's Bazar 4700", Lat: 21.4272, Lng: 91.9784, Featured: true, Status: "approved",
		Amenities: []string{"wifi", "parking", "pool", "restaurant", "room_service", "ac", "generator", "lift", "sea_view",
			"beach_access", "spa", "gym", "kids_zone", "airport_pickup", "laundry", "24h_front_desk", "cctv", "prayer_room"},
		Description: "Wake up to the sound of the Bay of Bengal. Ocean Breeze sits right on Kolatoli point of the world's longest natural sea beach, " +
			"with an infinity pool facing the sunset, a full-service spa, two restaurants serving fresh seafood and Bangladeshi classics, " +
			"and direct beach access. Airport pick-up from Cox's Bazar airport is complimentary for suites. Families love the kids' zone; " +
			"couples love the private sea-view balconies.",
		Rooms: []seedRoom{
			{Name: "Deluxe Sea View King", Category: "deluxe", Guest: "couple", Bed: "king", View: "Sea view", Adults: 2, Children: 1, Size: 380,
				Price: 9500, Weekend: 11500, Total: 18, Breakfast: true, Services: []string{"ac", "tv", "wifi", "balcony", "sea_view", "mini_fridge", "kettle", "bathtub", "breakfast"},
				Desc: "Private balcony facing the sea, king bed, rain shower and bathtub."},
			{Name: "Family Suite (2 bedrooms)", Category: "family", Guest: "family", Bed: "mixed", View: "Sea & pool view", Adults: 4, Children: 2, Size: 720,
				Price: 18500, Weekend: 21000, Total: 6, Breakfast: true, Services: []string{"ac", "tv", "wifi", "balcony", "sofa", "mini_fridge", "kettle", "extra_bed", "breakfast"},
				Desc: "Two bedrooms, a living room and a large balcony — perfect for families."},
			{Name: "Premier Twin", Category: "premium", Guest: "any", Bed: "twin", View: "City view", Adults: 2, Children: 1, Size: 320,
				Price: 7200, Total: 20, Breakfast: true, Services: defaultServices, Desc: "Two single beds, great for friends travelling together."},
			{Name: "Ocean Presidential Suite", Category: "suite", Guest: "couple", Bed: "king", View: "Panoramic sea view", Adults: 2, Children: 2, Size: 1200,
				Price: 42000, Weekend: 48000, Total: 2, Breakfast: true, Services: []string{"ac", "tv", "wifi", "balcony", "bathtub", "sofa", "work_desk", "safe_box", "breakfast", "sea_view"},
				Desc: "Top-floor suite with a wraparound terrace, jacuzzi and butler service."},
		}},
	{Owner: "coralcottage.hotel@example.com", OwnerName: "Rafiq Ahmed", Username: "coralblue_stmartin", Phone: "01711200002",
		Name: "Coral Blue Eco Cottage", Headline: "Bamboo cottages steps from the coral beach of Saint Martin's",
		Type: "eco_resort", Stars: 3, Spots: []string{"saint-martins-island", "coxs-bazar-sea-beach"}, Distances: []float64{0.1, 40},
		Address: "West Beach, Saint Martin's Island, Teknaf", Lat: 20.6237, Lng: 92.3234, Featured: true, Status: "approved",
		Amenities: []string{"restaurant", "generator", "sea_view", "beach_access", "bbq", "bonfire", "boat_ride", "garden"},
		Description: "Solar-powered bamboo and wood cottages on the quiet western beach of Saint Martin's — Bangladesh's only coral island. " +
			"Fresh coconut every morning, a seafood BBQ under the stars every night, and snorkelling trips to Chhera Dwip arranged by our team. " +
			"Electricity from solar + generator until midnight. We help with ship tickets from Teknaf.",
		Rooms: []seedRoom{
			{Name: "Sea-facing Bamboo Cottage", Category: "cottage", Guest: "couple", Bed: "queen", View: "Sea view", Adults: 2, Children: 1, Size: 260,
				Price: 4500, Weekend: 5500, Total: 8, Breakfast: true, Services: []string{"hot_water", "attached_bath", "balcony", "sea_view", "breakfast"},
				Desc: "Private veranda with hammock facing the sea."},
			{Name: "Family Cottage", Category: "family", Guest: "family", Bed: "mixed", Adults: 4, Children: 2, Size: 400,
				Price: 7000, Weekend: 8200, Total: 4, Breakfast: true, Services: []string{"hot_water", "attached_bath", "balcony", "extra_bed", "breakfast"},
				Desc: "One double and two single beds."},
			{Name: "Backpacker Dorm Bed", Category: "dormitory", Guest: "bachelor", Bed: "bunk", Adults: 1, Size: 80,
				Price: 900, Total: 12, Services: []string{"hot_water", "toiletries"}, Desc: "Bed in a 6-bed dorm, lockers included."},
		}},
	{Owner: "cloudvalley.hotel@example.com", OwnerName: "Shuvo Chakma", Username: "sajek_cloudvalley", Phone: "01711200003",
		Name: "Sajek Cloud Valley Resort", Headline: "Wooden cottages above the clouds at Ruilui Para",
		Type: "resort", Stars: 4, Spots: []string{"sajek-valley", "kaptai-lake"}, Distances: []float64{0.3, 95},
		Address: "Ruilui Para, Sajek Valley, Baghaichhari, Rangamati", Lat: 23.3820, Lng: 92.2938, Featured: true, Status: "approved",
		Amenities: []string{"restaurant", "generator", "hill_view", "bonfire", "bbq", "garden", "24h_front_desk"},
		Description: "Watch the sea of clouds roll over the Mizoram hills from your private balcony. Cloud Valley is built from local wood by " +
			"Chakma and Lushai carpenters, serves bamboo chicken and pahari dishes, and organises sunrise walks to Konglak Para. " +
			"Jeeps from Khagrachhari can be arranged by our desk.",
		Rooms: []seedRoom{
			{Name: "Cloud View Couple Cottage", Category: "cottage", Guest: "couple", Bed: "queen", View: "Valley & cloud view", Adults: 2, Children: 1, Size: 240,
				Price: 6500, Weekend: 8500, Total: 6, Breakfast: true, Services: []string{"hot_water", "attached_bath", "balcony", "hill_view", "breakfast"},
				Desc: "Glass-front cottage on the hill edge."},
			{Name: "Group Cottage (6 guests)", Category: "family", Guest: "group", Bed: "mixed", Adults: 6, Children: 2, Size: 520,
				Price: 12000, Weekend: 14500, Total: 3, Breakfast: true, Services: []string{"hot_water", "attached_bath", "balcony", "extra_bed", "breakfast"},
				Desc: "Ideal for friends' trips — two rooms and a shared balcony."},
			{Name: "Standard Hill Room", Category: "standard", Guest: "any", Bed: "double", Adults: 2, Size: 180,
				Price: 3800, Weekend: 4800, Total: 10, Services: []string{"hot_water", "attached_bath"}, Desc: "Simple, clean and cosy."},
		}},
	{Owner: "teagarden.hotel@example.com", OwnerName: "Nasima Begum", Username: "teagarden_srimangal", Phone: "01711200004",
		Name: "Tea Garden Eco Resort Sreemangal", Headline: "Bungalows inside a working tea estate near Lawachara forest",
		Type: "eco_resort", Stars: 4, Spots: []string{"lawachara-national-park", "madhabkunda-waterfall"}, Distances: []float64{3.5, 55},
		Address: "Radhanagar, Sreemangal, Moulvibazar", Lat: 24.2930, Lng: 91.7400, Status: "approved",
		Amenities: []string{"wifi", "parking", "pool", "restaurant", "ac", "generator", "garden", "bbq", "kids_zone", "laundry", "prayer_room"},
		Description: "Stay among rolling tea bushes in colonial-style bungalows. Join a tea-plucking session with the garden workers, " +
			"taste the famous seven-layer tea, cycle to Lawachara rainforest to spot hoolock gibbons, and relax by the pool overlooking the estate.",
		Rooms: []seedRoom{
			{Name: "Tea Bungalow Double", Category: "deluxe", Guest: "couple", Bed: "king", View: "Tea garden view", Adults: 2, Children: 1, Size: 340,
				Price: 7800, Weekend: 9200, Total: 10, Breakfast: true, Services: []string{"ac", "tv", "wifi", "balcony", "kettle", "breakfast"}},
			{Name: "Family Bungalow", Category: "family", Guest: "family", Bed: "mixed", Adults: 4, Children: 2, Size: 560,
				Price: 12500, Weekend: 14000, Total: 5, Breakfast: true, Services: []string{"ac", "tv", "wifi", "balcony", "sofa", "extra_bed", "breakfast"}},
			{Name: "Standard Garden Room", Category: "standard", Guest: "any", Bed: "double", Adults: 2, Size: 220,
				Price: 4800, Total: 12, Services: defaultServices},
		}},
	{Owner: "riverside.hotel@example.com", OwnerName: "Abdul Karim", Username: "jaflong_riverside", Phone: "01711200005",
		Name: "Jaflong Riverside Hotel", Headline: "Rooms facing the Piyain river and the Meghalaya hills",
		Type: "hotel", Stars: 3, Spots: []string{"jaflong", "ratargul-swamp-forest"}, Distances: []float64{0.5, 42},
		Address: "Mamar Bazar, Jaflong, Gowainghat, Sylhet", Lat: 25.1636, Lng: 92.0177, Status: "approved",
		Amenities: []string{"wifi", "parking", "restaurant", "ac", "generator", "hill_view", "boat_ride", "24h_front_desk"},
		Description: "The closest hotel to Jaflong zero point. Watch the stone collectors on the crystal-clear Piyain river from your window, " +
			"take a boat to the Dauki bridge, and visit the Khasia tea villages. Our team arranges day trips to Ratargul swamp forest and Bichanakandi.",
		Rooms: []seedRoom{
			{Name: "River View Deluxe", Category: "deluxe", Guest: "couple", Bed: "queen", View: "River view", Adults: 2, Children: 1, Size: 280,
				Price: 4200, Weekend: 5000, Total: 12, Services: []string{"ac", "tv", "wifi", "balcony", "hot_water"}},
			{Name: "Bachelor Triple", Category: "standard", Guest: "bachelor", Bed: "mixed", Adults: 3, Size: 260,
				Price: 3600, Total: 8, Services: []string{"ac", "wifi", "hot_water", "attached_bath"}, Desc: "Three single beds — popular with student groups."},
			{Name: "Family Room", Category: "family", Guest: "family", Bed: "mixed", Adults: 3, Children: 2, Size: 340,
				Price: 5500, Weekend: 6300, Total: 6, Services: defaultServices},
		}},
	{Owner: "sunrise.hotel@example.com", OwnerName: "Mizanur Rahman", Username: "kuakata_sunrise", Phone: "01711200006",
		Name: "Kuakata Sunrise Beach Hotel", Headline: "See both sunrise and sunset from the same beach",
		Type: "hotel", Stars: 3, Spots: []string{"kuakata-sea-beach"}, Distances: []float64{0.3},
		Address: "Zero Point Road, Kuakata, Patuakhali", Lat: 21.8160, Lng: 90.1200, Status: "approved",
		Amenities: []string{"wifi", "parking", "restaurant", "ac", "generator", "sea_view", "beach_access", "lift", "laundry"},
		Description: "Kuakata is one of the few beaches on earth where you can watch the sun rise and set over the sea. Our rooftop restaurant " +
			"has the best view of both, and we run morning motorbike trips to Gangamati and the red crab beach.",
		Rooms: []seedRoom{
			{Name: "Sea View Double", Category: "deluxe", Guest: "couple", Bed: "double", View: "Sea view", Adults: 2, Children: 1, Size: 260,
				Price: 3800, Weekend: 4500, Total: 14, Services: []string{"ac", "tv", "wifi", "balcony", "sea_view"}},
			{Name: "Standard Twin", Category: "standard", Guest: "any", Bed: "twin", Adults: 2, Size: 200,
				Price: 2500, Total: 16, Services: defaultServices},
			{Name: "Family Quad", Category: "family", Guest: "family", Bed: "mixed", Adults: 4, Children: 1, Size: 360,
				Price: 5200, Weekend: 6000, Total: 6, Services: defaultServices},
		}},
	{Owner: "mangrove.hotel@example.com", OwnerName: "Sabbir Hasan", Username: "mangrove_lodge", Phone: "01711200007",
		Name: "Sundarbans Mangrove Lodge", Headline: "Eco lodge at the edge of the world's largest mangrove forest",
		Type: "eco_resort", Stars: 3, Spots: []string{"sundarbans", "sixty-dome-mosque"}, Distances: []float64{5, 32},
		Address: "Mongla Port Road, Bagerhat", Lat: 22.4890, Lng: 89.6040, Status: "approved",
		Amenities: []string{"restaurant", "generator", "boat_ride", "garden", "bbq", "parking", "24h_front_desk"},
		Description: "Our lodge is the starting point for licensed Sundarbans boat safaris — spot spotted deer, crocodiles, kingfishers and, " +
			"if you are lucky, the Royal Bengal tiger. Rooms are built on stilts with river views; meals are home-cooked with river fish and honey from the forest.",
		Rooms: []seedRoom{
			{Name: "Stilt Cottage", Category: "cottage", Guest: "couple", Bed: "queen", View: "River view", Adults: 2, Children: 1, Size: 230,
				Price: 3500, Weekend: 4200, Total: 8, Breakfast: true, Services: []string{"hot_water", "attached_bath", "balcony", "breakfast"}},
			{Name: "Group Dorm (8 beds)", Category: "dormitory", Guest: "group", Bed: "bunk", Adults: 8, Size: 400,
				Price: 7200, Total: 2, Services: []string{"hot_water", "toiletries"}},
		}},
	{Owner: "hilltop.hotel@example.com", OwnerName: "Mong Sing Marma", Username: "bandarban_hilltop", Phone: "01711200008",
		Name: "Bandarban Hilltop Resort", Headline: "Infinity views over the Chittagong Hill Tracts",
		Type: "resort", Stars: 4, Spots: []string{"boga-lake", "nafakhum-waterfall"}, Distances: []float64{65, 80},
		Address: "Chimbuk Road, Milanchari, Bandarban", Lat: 22.1950, Lng: 92.2180, Status: "approved",
		Amenities: []string{"wifi", "parking", "pool", "restaurant", "ac", "generator", "hill_view", "bonfire", "garden", "24h_front_desk"},
		Description: "Perched on a ridge 1,000 ft above Bandarban town, our resort is the perfect base for Nilgiri, Boga Lake and the Nafakhum " +
			"waterfall trek. We arrange chander gari (jeeps), licensed trekking guides and army permissions for the remote trails.",
		Rooms: []seedRoom{
			{Name: "Hill View Deluxe", Category: "deluxe", Guest: "couple", Bed: "king", View: "Hill view", Adults: 2, Children: 1, Size: 320,
				Price: 6800, Weekend: 8000, Total: 12, Breakfast: true, Services: []string{"ac", "tv", "wifi", "balcony", "hill_view", "breakfast"}},
			{Name: "Super Deluxe Twin", Category: "super_deluxe", Guest: "any", Bed: "twin", View: "Valley view", Adults: 2, Children: 1, Size: 340,
				Price: 7500, Weekend: 8800, Total: 8, Breakfast: true, Services: []string{"ac", "tv", "wifi", "balcony", "breakfast"}},
			{Name: "Ladies' Group Room", Category: "family", Guest: "female_only", Bed: "mixed", Adults: 4, Size: 380,
				Price: 8200, Total: 3, Breakfast: true, Services: []string{"ac", "wifi", "hot_water", "breakfast"}, Desc: "Female-only floor with a female caretaker."},
		}},
	{Owner: "heritage.hotel@example.com", OwnerName: "Faria Islam", Username: "olddhaka_heritage", Phone: "01711200009",
		Name: "Old Dhaka Heritage Hotel", Headline: "Boutique stay a short rickshaw ride from Lalbagh Fort",
		Type: "hotel", Stars: 4, Spots: []string{"lalbagh-fort", "ahsan-manzil"}, Distances: []float64{0.6, 1.8},
		Address: "Lalbagh Road, Old Dhaka 1211", Lat: 23.7190, Lng: 90.3880, Status: "approved",
		Amenities: []string{"wifi", "restaurant", "room_service", "ac", "generator", "lift", "airport_pickup", "laundry", "24h_front_desk", "cctv", "conference_hall"},
		Description: "A restored 1930s mansion turned boutique hotel in the heart of Puran Dhaka. Walk to Lalbagh Fort, take a rickshaw to Ahsan Manzil " +
			"and Sadarghat, and taste the legendary kacchi biryani in the lanes around us. Our rooftop serves Old Dhaka breakfasts every morning.",
		Rooms: []seedRoom{
			{Name: "Heritage Deluxe King", Category: "deluxe", Guest: "couple", Bed: "king", Adults: 2, Children: 1, Size: 300,
				Price: 6500, Total: 10, Breakfast: true, Services: []string{"ac", "tv", "wifi", "work_desk", "kettle", "safe_box", "breakfast"}},
			{Name: "Executive Suite", Category: "suite", Guest: "any", Bed: "king", Adults: 2, Children: 2, Size: 520,
				Price: 11500, Total: 3, Breakfast: true, Services: []string{"ac", "tv", "wifi", "sofa", "work_desk", "bathtub", "breakfast"}},
			{Name: "Business Single", Category: "standard", Guest: "bachelor", Bed: "single", Adults: 1, Size: 160,
				Price: 3500, Total: 8, Services: []string{"ac", "tv", "wifi", "work_desk", "hot_water"}},
		}},
	{Owner: "lakeview.hotel@example.com", OwnerName: "Tanjila Chakma", Username: "kaptai_lakeview", Phone: "01711200010",
		Name: "Kaptai Lake View Resort", Headline: "Floating restaurant and boat trips on Kaptai Lake",
		Type: "resort", Stars: 3, Spots: []string{"kaptai-lake", "sajek-valley"}, Distances: []float64{0.2, 110},
		Address: "Tabalchhari, Rangamati Sadar", Lat: 22.6400, Lng: 92.1900, Status: "approved",
		Amenities: []string{"wifi", "parking", "restaurant", "ac", "generator", "lake_view", "boat_ride", "garden", "kids_zone"},
		Description: "Lakeside cottages with private jetties on Bangladesh's largest man-made lake. Take our boat to the hanging bridge, Shuvolong waterfall " +
			"and the floating markets; dine on the floating restaurant at sunset.",
		Rooms: []seedRoom{
			{Name: "Lake View Cottage", Category: "cottage", Guest: "couple", Bed: "queen", View: "Lake view", Adults: 2, Children: 1, Size: 260,
				Price: 5200, Weekend: 6200, Total: 8, Breakfast: true, Services: []string{"ac", "wifi", "balcony", "hot_water", "breakfast"}},
			{Name: "Family Lake Villa", Category: "villa", Guest: "family", Bed: "mixed", View: "Lake view", Adults: 4, Children: 2, Size: 620,
				Price: 11000, Weekend: 12500, Total: 3, Breakfast: true, Services: []string{"ac", "tv", "wifi", "balcony", "sofa", "extra_bed", "breakfast"}},
		}},
	{Owner: "haor.hotel@example.com", OwnerName: "Jamal Uddin", Username: "tanguar_boatinn", Phone: "01711200011",
		Name: "Tanguar Haor Houseboat Inn", Headline: "Sleep on a traditional houseboat on the wetland",
		Type: "guest_house", Stars: 2, Spots: []string{"tanguar-haor"}, Distances: []float64{0},
		Address: "Tahirpur Ghat, Sunamganj", Lat: 25.1500, Lng: 91.0700, Status: "pending",
		Amenities: []string{"restaurant", "generator", "lake_view", "boat_ride"},
		Description: "Two-day houseboat trips across Tanguar Haor with cabins, a cook on board and stops at Watch Tower, Niladri Lake and Barikka Tila. " +
			"Life jackets and solar lights on every boat.",
		Rooms: []seedRoom{{Name: "Houseboat Cabin", Category: "cottage", Guest: "any", Bed: "double", Adults: 2, Size: 120, Price: 3200, Total: 6,
			Services: []string{"toiletries"}}}},
	{Owner: "paharpur.hotel@example.com", OwnerName: "Rezaul Karim", Username: "paharpur_guest", Phone: "01711200012",
		Name: "Paharpur Vihara Guest House", Headline: "Simple rooms near the UNESCO World Heritage site",
		Type: "guest_house", Stars: 1, Spots: []string{"paharpur-buddhist-vihara"}, Distances: []float64{1},
		Address: "Paharpur, Badalgachhi, Naogaon", Lat: 25.0310, Lng: 88.9770, Status: "draft",
		Amenities:   []string{"parking", "generator"},
		Description: "Draft listing (demo): the hotel owner is still filling in the details.",
		Rooms:       []seedRoom{{Name: "Standard Double", Category: "standard", Guest: "any", Bed: "double", Adults: 2, Size: 150, Price: 1800, Total: 5}}},
}

type spotRow struct {
	ID         uuid.UUID
	Slug       string
	DistrictID int
	DivisionID int
}

func seedHotelData(ctx context.Context, db *gorm.DB, cfg *config.Config) error {
	repo := repository.NewPostgres(db)
	hash, err := password.NewHasher(cfg.Security.BcryptCost).Hash(SeedPassword)
	if err != nil {
		return err
	}
	ledger := hservice.New(hservice.Options{LedgerKey: hservice.DeriveLedgerKey(cfg.Security.DataEncryptionKey)})
	now := time.Now().UTC()

	var spots []spotRow
	if err := db.WithContext(ctx).Raw("SELECT id, slug, district_id, division_id FROM tourist_spots WHERE deleted_at IS NULL").Scan(&spots).Error; err != nil {
		return err
	}
	bySlug := map[string]spotRow{}
	for _, s := range spots {
		bySlug[s.Slug] = s
	}
	var admin struct{ ID uuid.UUID }
	db.WithContext(ctx).Raw("SELECT id FROM users WHERE email = ?", "admin@cholobangladesh.com").Scan(&admin)

	created := 0
	var hotelIDs []uuid.UUID
	for hi, sh := range seedHotels {
		email := strings.ToLower(sh.Owner)
		if exists, err := repo.EmailExists(ctx, email); err != nil {
			return err
		} else if exists {
			fmt.Printf("• skip   hotel  %s (already exists)\n", email)
			var row struct{ ID uuid.UUID }
			db.WithContext(ctx).Raw("SELECT h.id FROM hotels h JOIN users u ON u.id = h.owner_id WHERE u.email = ?", email).Scan(&row)
			hotelIDs = append(hotelIDs, row.ID)
			continue
		}
		first, ok := bySlug[sh.Spots[0]]
		if !ok {
			return fmt.Errorf("seed hotels: tourist spot %q missing — run the main seed first", sh.Spots[0])
		}
		p, _ := phone.NormalizeBD(sh.Phone)
		username := sh.Username
		u := &domain.User{ID: uuid.Must(uuid.NewV7()), Role: domain.RoleHotel, Status: domain.StatusActive, Username: &username,
			Email: &email, EmailVerifiedAt: &now, PasswordHash: &hash, TokenVersion: 1}
		u.Profile = &domain.UserProfile{UserID: u.ID, FullName: sh.OwnerName, CountryCode: s("BD"), PreferredLanguage: "bn",
			WhatsappNumber: &p, AvatarURL: s(avatar(sh.OwnerName))}
		if err := repo.CreateUser(ctx, u); err != nil {
			return fmt.Errorf("seed hotel owner %s: %w", email, err)
		}

		h := &hdomain.Hotel{ID: uuid.Must(uuid.NewV7()), OwnerID: u.ID, Slug: webSlug(sh.Name), Name: sh.Name, Headline: s(sh.Headline),
			Description: sh.Description, PropertyType: sh.Type, StarRating: sh.Stars, DivisionID: &first.DivisionID,
			DistrictID: &first.DistrictID, Address: s(sh.Address), Latitude: &sh.Lat, Longitude: &sh.Lng,
			GoogleMapURL: s(fmt.Sprintf("https://www.google.com/maps/search/?api=1&query=%.4f,%.4f", sh.Lat, sh.Lng)),
			CheckInTime:  "14:00", CheckOutTime: "12:00", Amenities: pq.StringArray(sh.Amenities),
			Policies: s("• Valid photo ID (NID / passport) required at check-in.\n• Unmarried couples: please carry ID as per local rules.\n" +
				"• No smoking inside rooms.\n• Pets are not allowed.\n• Outside food is allowed in rooms only."),
			CancellationPolicy:   s("Free cancellation before payment. Paid bookings: contact CholoBangladesh support — full refund up to 72 hours before check-in, 50% within 72 hours."),
			TradeLicenseNumber:   s(fmt.Sprintf("TRAD/%s/2025/%05d", strings.ToUpper(sh.Username[:3]), 10234+hi*17)),
			TradeLicensePublicID: s("demo/trade-license-" + sh.Username),
			SupportPhone:         &p, SupportEmail: s("reservation@" + strings.ReplaceAll(sh.Username, "_", "") + ".example.com"), SupportWhatsapp: &p,
			SupportContacts: jsonb.From([]hdomain.SupportContact{
				{Name: sh.OwnerName, Role: "General manager", Phone: p, Email: email},
				{Name: "Front desk (24 h)", Role: "Reception", Phone: p, WhatsApp: p},
				{Name: "Reservations", Role: "Booking & groups", Email: "reservation@" + strings.ReplaceAll(sh.Username, "_", "") + ".example.com"},
			}),
			Status: sh.Status, IsFeatured: sh.Featured, CommissionPercent: 10, CreatedAt: now, UpdatedAt: now}
		if sh.Status != "draft" {
			h.SubmittedAt = &now
		}
		if sh.Status == "approved" {
			h.ReviewedAt = &now
			if admin.ID != uuid.Nil {
				h.ReviewedBy = &admin.ID
			}
			h.PayoutMethod, h.PayoutAccountName, h.PayoutAccountLast4 = s("bank"), s(sh.Name+" Ltd"), s(fmt.Sprintf("%04d", 1000+hi*37))
			h.PayoutBankName, h.PayoutBranch = s("Dutch-Bangla Bank"), s("Main branch")
		}
		if sh.Status == "draft" {
			h.TradeLicensePublicID = nil
		}
		if err := db.WithContext(ctx).Omit(clause.Associations).Create(h).Error; err != nil {
			return fmt.Errorf("seed hotel %s: %w", sh.Name, err)
		}

		// gallery: 5 exterior/area photos + 2 common areas (rotated per hotel so every hotel looks different)
		imgs := []hdomain.Image{}
		for k := 0; k < 5; k++ {
			imgs = append(imgs, hdomain.Image{ID: uuid.Must(uuid.NewV7()), HotelID: h.ID, URL: unsplash(exteriorPhotos[(hi*3+k)%len(exteriorPhotos)]), Position: k, CreatedAt: now})
		}
		for k := 0; k < 2; k++ {
			imgs = append(imgs, hdomain.Image{ID: uuid.Must(uuid.NewV7()), HotelID: h.ID, URL: unsplash(commonPhotos[(hi+k)%len(commonPhotos)]), Position: 5 + k, CreatedAt: now})
		}
		if sh.Status == "draft" {
			imgs = imgs[:1]
		}
		if err := db.WithContext(ctx).Create(&imgs).Error; err != nil {
			return err
		}
		db.WithContext(ctx).Exec("UPDATE hotels SET cover_image_url = ? WHERE id = ?", imgs[0].URL, h.ID)

		for k, slug := range sh.Spots {
			if sp, ok := bySlug[slug]; ok {
				d := sh.Distances[k]
				db.WithContext(ctx).Create(&hdomain.HotelSpot{HotelID: h.ID, SpotID: sp.ID, DistanceKm: &d, Position: k})
			}
		}

		for k, sr := range sh.Rooms {
			services := sr.Services
			if services == nil {
				services = defaultServices
			}
			rt := &hdomain.RoomType{ID: uuid.Must(uuid.NewV7()), HotelID: h.ID, Name: sr.Name, Category: sr.Category, GuestType: sr.Guest,
				BedType: sr.Bed, Description: sr.Desc, MaxAdults: sr.Adults, MaxChildren: sr.Children, PricePerNight: sr.Price,
				TotalRooms: sr.Total, BreakfastIncluded: sr.Breakfast, Refundable: true, Services: pq.StringArray(services),
				IsActive: true, Position: k, CreatedAt: now, UpdatedAt: now}
			if sr.View != "" {
				rt.View = s(sr.View)
			}
			if sr.Size > 0 {
				rt.SizeSqft = i(sr.Size)
			}
			if sr.Weekend > 0 {
				rt.WeekendPrice = i(sr.Weekend)
			}
			if err := db.WithContext(ctx).Omit(clause.Associations).Create(rt).Error; err != nil {
				return err
			}
			rimgs := []hdomain.RoomImage{}
			for j := 0; j < 3; j++ {
				rimgs = append(rimgs, hdomain.RoomImage{ID: uuid.Must(uuid.NewV7()), RoomTypeID: rt.ID,
					URL: unsplash(roomPhotos[(hi*4+k*3+j)%len(roomPhotos)]), Position: j, CreatedAt: now})
			}
			if err := db.WithContext(ctx).Create(&rimgs).Error; err != nil {
				return err
			}
		}
		db.WithContext(ctx).Exec(`UPDATE hotels SET
			min_price = (SELECT MIN(LEAST(price_per_night, COALESCE(weekend_price, price_per_night))) FROM hotel_room_types WHERE hotel_id = hotels.id),
			max_price = (SELECT MAX(GREATEST(price_per_night, COALESCE(weekend_price, price_per_night))) FROM hotel_room_types WHERE hotel_id = hotels.id)
			WHERE id = ?`, h.ID)
		hotelIDs = append(hotelIDs, h.ID)
		created++
		fmt.Printf("✔ create hotel  %-36s %-10s %s / %s\n", sh.Name, sh.Status, email, SeedPassword)
	}
	fmt.Printf("hotels: %d created\n", created)
	if created > 0 {
		return seedHotelActivity(ctx, db, ledger, hotelIDs, admin.ID)
	}
	return nil
}

func webSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.ReplaceAll(name, "'", "")) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// seedHotelActivity adds demo bookings (past, in-house, upcoming), payments, a payout and reviews.
func seedHotelActivity(ctx context.Context, db *gorm.DB, ledger *hservice.Service, hotelIDs []uuid.UUID, adminID uuid.UUID) error {
	var tourists []struct {
		ID       uuid.UUID
		FullName string
		Email    string
	}
	db.WithContext(ctx).Raw(`SELECT u.id, p.full_name, u.email FROM users u JOIN user_profiles p ON p.user_id = u.id
		WHERE u.email IN ('emma@example.com', 'john@example.com', 'tanvir@example.com') ORDER BY u.email`).Scan(&tourists)
	if len(tourists) == 0 || adminID == uuid.Nil {
		fmt.Println("• skip   hotel bookings (demo tourists / admin missing)")
		return nil
	}
	loc, _ := time.LoadLocation("Asia/Dhaka")
	n := time.Now().In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
	now := time.Now().UTC()

	type plan struct {
		hotel, room, tourist int
		inDays, nights       int
		rooms, adults        int
		status               string
		payout               bool
		rating               float64
		comment              string
	}
	plans := []plan{
		{0, 0, 0, -40, 3, 1, 2, "completed", true, 4.5, "Stunning sea view from the balcony and the infinity pool at sunset is unreal. Breakfast buffet had great Bangladeshi options. Staff were very helpful with airport pick-up."},
		{0, 1, 1, -25, 2, 1, 4, "completed", true, 5, "Perfect family suite — kids loved the play zone and the beach is right outside. Will come back next winter!"},
		{0, 2, 2, -10, 2, 1, 2, "completed", false, 4, "Clean rooms and good food. The city-view twin is a bit noisy at night but great value."},
		{0, 0, 1, -1, 3, 1, 2, "checked_in", false, 0, ""},
		{0, 1, 0, 6, 4, 1, 3, "confirmed", false, 0, ""},
		{0, 0, 2, 14, 2, 2, 4, "confirmed", false, 0, ""},
		{1, 0, 0, -30, 2, 1, 2, "completed", true, 4.5, "Woke up to turquoise water every morning. The seafood BBQ was the highlight of our Saint Martin trip."},
		{2, 0, 1, -20, 2, 1, 2, "completed", false, 5, "Sea of clouds at sunrise right from the cottage. Magical. Bamboo chicken is a must."},
		{2, 1, 2, 9, 2, 1, 5, "confirmed", false, 0, ""},
		{3, 0, 0, -15, 2, 1, 2, "completed", false, 4.5, "Peaceful bungalow in the middle of the tea garden, the seven-layer tea tour was fun."},
		{4, 0, 2, -12, 1, 1, 2, "completed", false, 3.5, "Great river view and location but hot water was slow. Staff fixed it quickly though."},
		{8, 0, 1, -8, 2, 1, 2, "completed", false, 4, "Beautiful old building, walking distance to Lalbagh Fort. Amazing kacchi nearby."},
	}
	type roomRow struct {
		ID            uuid.UUID
		Name          string
		PricePerNight int
		WeekendPrice  *int
	}
	made := 0
	var payoutBookings []uuid.UUID
	payoutHotel := uuid.Nil
	for k, pl := range plans {
		if pl.hotel >= len(hotelIDs) || hotelIDs[pl.hotel] == uuid.Nil {
			continue
		}
		hid := hotelIDs[pl.hotel]
		var h struct {
			OwnerID           uuid.UUID
			CommissionPercent float64
		}
		db.WithContext(ctx).Raw("SELECT owner_id, commission_percent FROM hotels WHERE id = ?", hid).Scan(&h)
		var rooms []roomRow
		db.WithContext(ctx).Raw("SELECT id, name, price_per_night, weekend_price FROM hotel_room_types WHERE hotel_id = ? ORDER BY position", hid).Scan(&rooms)
		if pl.room >= len(rooms) {
			continue
		}
		rt := rooms[pl.room]
		t := tourists[pl.tourist%len(tourists)]
		in := today.AddDate(0, 0, pl.inDays)
		out := in.AddDate(0, 0, pl.nights)
		nights := []hdomain.Night{}
		per := 0
		for d := in; d.Before(out); d = d.AddDate(0, 0, 1) {
			p := rt.PricePerNight
			if rt.WeekendPrice != nil && (d.Weekday() == time.Thursday || d.Weekday() == time.Friday) {
				p = *rt.WeekendPrice
			}
			nights = append(nights, hdomain.Night{Date: d.Format(time.DateOnly), Price: p})
			per += p
		}
		total := per * pl.rooms
		comm, share := hservice.Split(total, h.CommissionPercent)
		paidAt := now.Add(-time.Duration(30-pl.inDays) * 24 * time.Hour)
		if pl.inDays > 0 {
			paidAt = now.Add(-time.Duration(k+1) * 6 * time.Hour)
		}
		b := &hdomain.Booking{ID: uuid.Must(uuid.NewV7()), Code: fmt.Sprintf("HB-DEMO%02d", k+1), HotelID: hid, RoomTypeID: rt.ID,
			OwnerID: h.OwnerID, UserID: t.ID, CheckIn: in, CheckOut: out, Nights: pl.nights, Rooms: pl.rooms, Adults: pl.adults,
			GuestName: t.FullName, GuestPhone: s("+8801711000" + fmt.Sprintf("%03d", 100+k)), GuestEmail: s(t.Email),
			RoomName: rt.Name, NightlyBreakdown: jsonb.From(nights), Subtotal: total, TotalAmount: total, Currency: "BDT",
			CommissionPercent: h.CommissionPercent, CommissionAmount: comm, HotelAmount: share, Status: pl.status,
			PaymentStatus: "paid", PaidAt: &paidAt, ConfirmedAt: &paidAt, AcceptedAt: &paidAt, CreatedAt: paidAt.Add(-5 * time.Minute), UpdatedAt: now}
		if pl.status == "checked_in" || pl.status == "completed" {
			ci := in.Add(14 * time.Hour)
			b.CheckedInAt = &ci
		}
		if pl.status == "completed" {
			co := out.Add(11 * time.Hour)
			b.CompletedAt = &co
		}
		b.IntegrityHash = ledger.SignBooking(b)
		if err := db.WithContext(ctx).Omit(clause.Associations).Create(b).Error; err != nil {
			return fmt.Errorf("seed hotel booking: %w", err)
		}
		pay := &hdomain.Payment{ID: uuid.Must(uuid.NewV7()), Gateway: "aamarpay", Mode: "sandbox",
			TranID: fmt.Sprintf("CBHDEMO%020d", k+1), BookingID: b.ID, HotelID: hid, PayerID: t.ID, Amount: total, Currency: "BDT",
			Status: "success", PaymentType: s([]string{"bKash", "Nagad", "VISA", "Rocket"}[k%4]), PgTxnID: s(fmt.Sprintf("DEMO-PG-%06d", 500000+k)),
			PaidAmount: ptrF(float64(total)), StoreAmount: ptrF(float64(total) * 0.985), ProcessingCharge: ptrF(float64(total) * 0.015),
			VerifiedAt: &paidAt, CreatedAt: paidAt.Add(-2 * time.Minute), UpdatedAt: paidAt}
		pay.IntegrityHash = ledger.SignPayment(pay)
		if err := db.WithContext(ctx).Omit(clause.Associations).Create(pay).Error; err != nil {
			return fmt.Errorf("seed hotel payment: %w", err)
		}
		db.WithContext(ctx).Exec("UPDATE hotels SET booking_count = booking_count + 1 WHERE id = ?", hid)
		if pl.payout && pl.hotel == 0 {
			payoutBookings = append(payoutBookings, b.ID)
			payoutHotel = hid
		}
		if pl.payout && pl.hotel != 0 { // other hotels: settle straight away in their own payout
			if err := seedPayout(ctx, db, ledger, hid, []uuid.UUID{b.ID}, adminID, k); err != nil {
				return err
			}
		}
		if pl.rating > 0 {
			created := out.Add(20 * time.Hour)
			rv := &hdomain.Review{ID: uuid.Must(uuid.NewV7()), BookingID: b.ID, HotelID: hid, UserID: t.ID, Rating: pl.rating,
				Comment: pl.comment, IsVisible: true, EditableUntil: created.Add(48 * time.Hour), CreatedAt: created, UpdatedAt: created}
			if k == 0 {
				rv.HotelReply, rv.RepliedAt = s("Thank you Emma! We are so happy you enjoyed the sunsets — see you again at Ocean Breeze."), &now
			}
			if err := db.WithContext(ctx).Omit(clause.Associations).Create(rv).Error; err != nil {
				return err
			}
			if k == 0 || k == 7 {
				db.WithContext(ctx).Create(&hdomain.ReviewImage{ID: uuid.Must(uuid.NewV7()), ReviewID: rv.ID,
					URL: unsplash(exteriorPhotos[k%len(exteriorPhotos)]), CreatedAt: created})
			}
		}
		made++
	}
	if len(payoutBookings) > 0 {
		if err := seedPayout(ctx, db, ledger, payoutHotel, payoutBookings, adminID, 99); err != nil {
			return err
		}
	}
	db.WithContext(ctx).Exec(`UPDATE hotels SET (rating_avg, rating_count) = (
		SELECT COALESCE(ROUND(AVG(rating)::numeric, 2), 0), count(*) FROM hotel_reviews WHERE is_visible AND hotel_id = hotels.id)`)
	fmt.Printf("✔ hotel demo activity: %d bookings (paid), payouts and reviews\n", made)
	return nil
}

func seedPayout(ctx context.Context, db *gorm.DB, ledger *hservice.Service, hotelID uuid.UUID, ids []uuid.UUID, adminID uuid.UUID, k int) error {
	var sum struct{ Amount, Gross, Comm, N int }
	db.WithContext(ctx).Raw(`SELECT COALESCE(SUM(hotel_amount),0) AS amount, COALESCE(SUM(total_amount),0) AS gross,
		COALESCE(SUM(commission_amount),0) AS comm, count(*) AS n FROM hotel_bookings WHERE id IN ?`, ids).Scan(&sum)
	p := &hdomain.Payout{ID: uuid.Must(uuid.NewV7()), Code: fmt.Sprintf("PO-DEMO%02d", k), HotelID: hotelID, Amount: sum.Amount,
		GrossAmount: sum.Gross, Commission: sum.Comm, Currency: "BDT", BookingCount: sum.N, Method: "bank",
		Reference: fmt.Sprintf("DBBL-FT-%08d", 88210000+k), Note: s("Demo settlement"), AccountSnapshot: s("bank · Dutch-Bangla Bank · •••• demo"),
		CreatedBy: adminID, CreatedAt: time.Now().UTC().Add(-48 * time.Hour)}
	p.IntegrityHash = ledger.SignPayout(p)
	if err := db.WithContext(ctx).Omit(clause.Associations).Create(p).Error; err != nil {
		return err
	}
	return db.WithContext(ctx).Exec("UPDATE hotel_bookings SET payout_id = ? WHERE id IN ?", p.ID, ids).Error
}

func ptrF(v float64) *float64 { return &v }
